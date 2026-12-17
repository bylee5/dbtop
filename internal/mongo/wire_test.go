package mongo

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"dbtop/internal/grid"

	"github.com/xdg-go/scram"
	"go.mongodb.org/mongo-driver/v2/bson"
)

// MongoDB 프로토콜로 정해진 답을 하는 가짜 서버. 진짜 드라이버로 접속, 인증, 커서, 오류 처리를 확인한다.

type fakeServer struct {
	t      *testing.T
	ln     net.Listener
	addr   string
	users  map[string]string // 있으면 SCRAM-SHA-256 인증을 요구한다
	hello  bson.D            // hello 응답에 더할 값
	answer func(db string, cmd *grid.Doc) bson.D
	mu     sync.Mutex
	seen   []string
	conns  []net.Conn
}

func startFake(t *testing.T, f *fakeServer) *fakeServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f.t, f.ln, f.addr = t, ln, ln.Addr().String()
	t.Cleanup(func() { ln.Close(); f.drop() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.conns = append(f.conns, c)
			f.mu.Unlock()
			go f.serve(c)
		}
	}()
	return f
}

// drop은 지금 있는 연결을 모두 끊는다.
func (f *fakeServer) drop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.conns {
		c.Close()
	}
	f.conns = nil
}

func (f *fakeServer) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.seen)
}

func failure(code int32, name, msg string) bson.D {
	return bson.D{{Key: "ok", Value: 0.0}, {Key: "errmsg", Value: msg}, {Key: "code", Value: code}, {Key: "codeName", Value: name}}
}

func cursor(docs ...bson.D) bson.D {
	return bson.D{{Key: "cursor", Value: bson.D{{Key: "firstBatch", Value: docs}, {Key: "id", Value: int64(0)}, {Key: "ns", Value: "x.y"}}}, {Key: "ok", Value: 1.0}}
}

func (f *fakeServer) serve(c net.Conn) {
	defer c.Close()
	authed := f.users == nil
	var conv *scram.ServerConversation
	for {
		head := make([]byte, 16)
		if _, err := io.ReadFull(c, head); err != nil {
			return
		}
		le := binary.LittleEndian
		body := make([]byte, le.Uint32(head)-16)
		if _, err := io.ReadFull(c, body); err != nil {
			return
		}
		legacy := le.Uint32(head[12:]) == 2004 // OP_QUERY: 첫 hello
		raw := body[5:]                        // OP_MSG: flags(4) + section 종류(1)
		if legacy {
			raw = body[4+strings.IndexByte(string(body[4:]), 0)+1+8:]
		}
		cmd, err := toDoc(raw[:le.Uint32(raw)])
		if err != nil {
			f.t.Error(err)
			return
		}
		name, db := cmd.Keys()[0], str(cmd, "$db")
		var reply bson.D
		switch strings.ToLower(name) {
		case "hello", "ismaster":
			reply = append(bson.D{
				{Key: "ok", Value: 1.0}, {Key: "isWritablePrimary", Value: true}, {Key: "ismaster", Value: true}, {Key: "helloOk", Value: true},
				{Key: "maxBsonObjectSize", Value: int32(16 << 20)}, {Key: "maxMessageSizeBytes", Value: int32(48000000)},
				{Key: "maxWriteBatchSize", Value: int32(100000)}, {Key: "minWireVersion", Value: int32(0)}, {Key: "maxWireVersion", Value: int32(25)},
			}, f.hello...)
			if cmd.Get("saslSupportedMechs") != nil {
				reply = append(reply, bson.E{Key: "saslSupportedMechs", Value: bson.A{"SCRAM-SHA-256"}})
			}
		case "saslstart", "saslcontinue":
			if conv == nil {
				srv, _ := scram.SHA256.NewServer(func(user string) (scram.StoredCredentials, error) {
					pw, ok := f.users[user]
					if !ok {
						return scram.StoredCredentials{}, fmt.Errorf("unknown user")
					}
					cl, _ := scram.SHA256.NewClient(user, pw, "")
					return cl.GetStoredCredentials(scram.KeyFactors{Salt: "0123456789abcdef", Iters: 4096}), nil
				})
				conv = srv.NewConversation()
			}
			if name == "saslStart" {
				f.mu.Lock()
				f.seen = append(f.seen, "auth "+db)
				f.mu.Unlock()
			}
			out, err := conv.Step(string(cmd.Get("payload").(bson.Binary).Data))
			if err != nil {
				reply, conv = failure(18, "AuthenticationFailed", "Authentication failed."), nil
				break
			}
			authed = conv.Valid()
			reply = bson.D{{Key: "ok", Value: 1.0}, {Key: "conversationId", Value: int32(1)}, {Key: "done", Value: conv.Done()},
				{Key: "payload", Value: bson.Binary{Data: []byte(out)}}}
		case "endsessions":
			reply = bson.D{{Key: "ok", Value: 1.0}}
		default:
			if !authed {
				reply = failure(13, "Unauthorized", "Command "+name+" requires authentication")
				break
			}
			f.mu.Lock()
			f.seen = append(f.seen, db+" "+name)
			f.mu.Unlock()
			if reply = f.answer(db, cmd); reply == nil {
				reply = failure(59, "CommandNotFound", "no such command: '"+name+"'")
			}
		}
		out, err := bson.Marshal(reply)
		if err != nil {
			f.t.Error(err)
			return
		}
		op, prefix := uint32(2013), make([]byte, 5)
		if legacy {
			op, prefix = 1, make([]byte, 20) // OP_REPLY
			le.PutUint32(prefix[16:], 1)
		}
		msg := le.AppendUint32(nil, uint32(16+len(prefix)+len(out)))
		msg = le.AppendUint32(msg, 1)
		msg = append(msg, head[4:8]...)
		msg = le.AppendUint32(msg, op)
		if _, err := c.Write(append(append(msg, prefix...), out...)); err != nil {
			return
		}
	}
}

func basicAnswer(db string, cmd *grid.Doc) bson.D {
	ok := bson.E{Key: "ok", Value: 1.0}
	switch cmd.Keys()[0] {
	case "serverStatus":
		return bson.D{{Key: "host", Value: "fake:1"}, {Key: "process", Value: "mongod"}, {Key: "uptimeMillis", Value: time.Now().UnixMilli()}, ok}
	case "aggregate":
		return cursor(bson.D{{Key: "opid", Value: int32(7)}, {Key: "op", Value: "query"}, {Key: "active", Value: true}, {Key: "client", Value: "c:1"}},
			bson.D{{Key: "opid", Value: int32(8)}, {Key: "appName", Value: AppName}})
	case "listDatabases":
		return bson.D{{Key: "databases", Value: bson.A{bson.D{{Key: "name", Value: "a"}}, bson.D{{Key: "name", Value: "b"}}}}, ok}
	case "dbStats":
		if db == "b" {
			return failure(13, "Unauthorized", "not authorized on b")
		}
		return bson.D{{Key: "db", Value: db}, {Key: "storageSize", Value: 5.0}, ok}
	case "replSetGetStatus":
		return bson.D{{Key: "set", Value: "rs0"}, {Key: "members", Value: bson.A{}}, ok}
	case "find":
		at := uint32(1000)
		if cmd.Num("sort", "$natural") < 0 {
			at = 4600
		}
		return cursor(bson.D{{Key: "ts", Value: bson.Timestamp{T: at, I: 1}}})
	case "killOp", "killSessions":
		return bson.D{ok}
	}
	return nil
}

func fakeCollector(t *testing.T, o ConnectOpts) *Collector {
	c := NewCollector(o)
	t.Cleanup(c.Close)
	return c
}

func TestWireCollect(t *testing.T) {
	var last *grid.Doc
	f := startFake(t, &fakeServer{answer: func(db string, cmd *grid.Doc) bson.D {
		if k := cmd.Keys()[0]; strings.HasPrefix(k, "kill") {
			last = cmd
		}
		return basicAnswer(db, cmd)
	}})
	c, ctx := fakeCollector(t, ConnectOpts{URI: "mongodb://" + f.addr}), context.Background()
	get := func(mode byte) *Snapshot {
		t.Helper()
		s, err := c.Collect(ctx, mode, false)
		if err != nil {
			t.Fatal(err)
		}
		return s.(*Snapshot)
	}
	if s := get(Queries); len(s.ops) != 1 || s.ops[0].IDText != "7" || str(s.status, "host") != "fake:1" {
		t.Errorf("%+v", s)
	}
	if s := get(Replication); s.repl.Set != "rs0" || s.repl.Err != "" || s.repl.OplogWindow == nil || *s.repl.OplogWindow != 3600 {
		t.Errorf("%+v", s.repl)
	}
	if s := get(Databases); len(s.dbs) != 2 || s.dbs[0].onDisk() != 5 || s.dbs[1].Name != "b (error: Unauthorized: not authorized on b)" {
		t.Errorf("%+v", s.dbs)
	}
	n := len(f.commands())
	get(Databases) // 10초 동안은 다시 조회하지 않는다
	if got := f.commands()[n:]; len(got) != 1 {
		t.Error("cache:", got)
	}
	if _, err := c.Collect(ctx, Top, false); err == nil || err.Error() != "top failed (not supported on mongos?): CommandNotFound: no such command: 'top'" {
		t.Error(err)
	}

	// 서버가 준 opid와 lsid를 그대로 돌려보낸다
	lsid := grid.D("id", bson.Binary{Subtype: 4, Data: make([]byte, 16)}, "uid", bson.Binary{Data: []byte{1}})
	for _, x := range []struct {
		target     grid.KillTarget
		note, sent string
	}{
		{grid.KillTarget{What: "op", Data: int64(7)}, "killOp sent for opid 7", `{"killOp":1,"op":7,`},
		{grid.KillTarget{What: "op", Data: "sh:7"}, "killOp sent for opid sh:7", `{"killOp":1,"op":"sh:7",`},
		{grid.KillTarget{What: "session", Data: lsid}, "killSessions sent (transaction will be aborted)", `{"killSessions":[` + compact(lsid) + `],`},
	} {
		note, err := c.Kill(ctx, x.target)
		if err != nil || note != x.note || !strings.HasPrefix(compact(last), x.sent) {
			t.Errorf("%s %v\n%s", note, err, compact(last))
		}
	}

	f.drop() // 연결이 끊겨도 다음이나 그다음 수집에서 다시 접속한다
	var err error
	for range 3 {
		if _, err = c.Collect(ctx, Queries, false); err == nil {
			return
		}
	}
	t.Error("did not reconnect:", err)
}

func TestWireAuth(t *testing.T) {
	f := startFake(t, &fakeServer{users: map[string]string{"mon": "p@s:s/"}, answer: basicAnswer})
	ping := func(o ConnectOpts) error {
		return fakeCollector(t, o).Ping(context.Background())
	}
	base := "mongodb://" + f.addr
	if err := ping(ConnectOpts{URI: base, User: "mon", Password: "p@s:s/", HasPassword: true}); err != nil {
		t.Error(err)
	}
	if err := ping(ConnectOpts{URI: "mongodb://mon:p%40s%3As%2F@" + f.addr, AuthDB: "shop"}); err != nil {
		t.Error(err)
	}
	if err := ping(ConnectOpts{URI: "mongodb://mon@" + f.addr + "/?authSource=own", Password: "p@s:s/", HasPassword: true}); err != nil {
		t.Error("user in the URI, password from elsewhere:", err)
	}
	if got := strings.Join(f.commands(), ","); got != "auth admin,admin serverStatus,auth shop,admin serverStatus,auth own,admin serverStatus" {
		t.Error(got)
	}
	err := ping(ConnectOpts{URI: base, User: "mon", Password: "wrong", HasPassword: true})
	if err == nil || !strings.HasPrefix(friendlyError("s", err), "s: authentication failed (") || strings.Contains(err.Error(), "wrong") {
		t.Error(err)
	}
	t.Log(friendlyError("s", err), "|", err)
	if err := ping(ConnectOpts{URI: base}); err == nil || !strings.HasPrefix(friendlyError("s", err), "s requires authentication — pass credentials") {
		t.Error(err)
	}
}

func TestWireMembers(t *testing.T) {
	f := startFake(t, &fakeServer{answer: basicAnswer})
	f.hello = bson.D{{Key: "setName", Value: "rs0"}, {Key: "hosts", Value: bson.A{f.addr, "h2:27017"}}, {Key: "passives", Value: bson.A{"h3:27017"}},
		{Key: "arbiters", Value: bson.A{"h4:27017"}}, {Key: "me", Value: f.addr}}
	uri := "mongodb://" + f.addr + "/?appName=x"
	opened := openTargets(context.Background(), []target{{"rs", ConnectOpts{URI: uri, NoDirect: true}, true}, {"one", ConnectOpts{URI: uri}, false}})
	var got []string
	for _, o := range opened {
		c := o.C.(*Collector)
		got = append(got, o.Name+" "+c.opts.URI)
		if c.opts.NoDirect {
			t.Error("members must be direct")
		}
		c.Close()
	}
	want := []string{"rs/" + f.addr + " " + uri, "rs/h2:27017 mongodb://h2:27017/?appName=x", "rs/h3:27017 mongodb://h3:27017/?appName=x", "one " + uri}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	// 죽은 시드는 경고만 하고 시드로 남는다
	dead := "mongodb://127.0.0.1:1/?serverSelectionTimeoutMS=200"
	if o := openTargets(context.Background(), []target{{"dead", ConnectOpts{URI: dead}, true}}); len(o) != 1 || o[0].Name != "dead" {
		t.Error(o)
	}
}

// 응답이 없는 서버는 UI가 취소하면 바로 멈춘다.
func TestWireCancel(t *testing.T) {
	block := make(chan struct{})
	f := startFake(t, &fakeServer{answer: func(string, *grid.Doc) bson.D { <-block; return nil }})
	defer close(block)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := fakeCollector(t, ConnectOpts{URI: "mongodb://" + f.addr}).Collect(ctx, Queries, false)
	if err == nil || err.Error() != "serverStatus failed: timeout expired" || time.Since(start) > 3*time.Second {
		t.Error(err, time.Since(start))
	}
}
