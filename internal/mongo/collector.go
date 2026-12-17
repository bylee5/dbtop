package mongo

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"

	"go.mongodb.org/mongo-driver/v2/bson"
)

const (
	dbStatsCache = 10 * time.Second // dbStats는 비용이 클 수 있다
	maxDatabases = 500
)

// Collector는 서버 하나에 대한 연결과 수집이다. 한 번에 한 고루틴만 사용한다.
// 연결이 끊기면 드라이버가 다음 명령 때 다시 접속한다.
type Collector struct {
	opts  ConnectOpts
	run   runner
	dbs   []DBStat
	dbsAt time.Time
}

func NewCollector(o ConnectOpts) *Collector { return &Collector{opts: o} }

func (c *Collector) Close() {
	if c.run != nil {
		c.run.close()
		c.run = nil
	}
}

// collectError는 원래 오류를 유지하면서 메시지를 한 줄로 정리한다.
type collectError struct {
	what string
	err  error
}

func (e collectError) Error() string { return e.what + ": " + shortErr(e.err) }
func (e collectError) Unwrap() error { return e.err }

// runner는 클라이언트를 처음 쓸 때 만든다 (SRV 주소는 이때 DNS를 조회한다).
func (c *Collector) runner() (runner, error) {
	if c.run == nil {
		conn, err := openConn(c.opts)
		if err != nil {
			return nil, err
		}
		c.run = conn
	}
	return c.run, nil
}

func (c *Collector) command(ctx context.Context, db string, cmd bson.D) (*grid.Doc, error) {
	r, err := c.runner()
	if err != nil {
		return nil, err
	}
	return r.command(ctx, db, cmd)
}

func cmd(name string) bson.D { return bson.D{{Key: name, Value: 1}} }

func (c *Collector) serverStatus(ctx context.Context) (*grid.Doc, error) {
	d, err := c.command(ctx, "admin", cmd("serverStatus"))
	if err != nil {
		return nil, collectError{"serverStatus failed", err}
	}
	return d, nil
}

func (c *Collector) Ping(ctx context.Context) error {
	_, err := c.serverStatus(ctx)
	return err
}

func (c *Collector) Collect(ctx context.Context, mode byte, showIdle bool) (core.Snapshot, error) {
	s := &Snapshot{mode: mode}
	var err error
	if s.status, err = c.serverStatus(ctx); err != nil {
		return nil, err
	}
	switch mode {
	case Queries, Transactions, Locks:
		s.ops, err = c.currentOp(ctx, mode, showIdle)
		s.hasOps = err == nil
	case Replication, Overview: // 요약 화면의 복제 지연에도 쓴다
		s.repl = c.replStatus(ctx, mode == Replication)
		err = ctx.Err()
	case Top:
		var d *grid.Doc
		if d, err = c.command(ctx, "admin", cmd("top")); err != nil {
			err = collectError{"top failed (not supported on mongos?)", err}
		}
		s.top, s.hasTop = parseTop(d), err == nil
	case Databases:
		s.dbs, err = c.dbStats(ctx)
		s.hasDBs = err == nil
	}
	if err != nil {
		return nil, err
	}
	s.taken = time.Now()
	return s, nil
}

func (c *Collector) currentOp(ctx context.Context, mode byte, showIdle bool) ([]Op, error) {
	pipeline := bson.A{bson.D{{Key: "$currentOp", Value: bson.D{
		{Key: "allUsers", Value: true},
		{Key: "idleConnections", Value: showIdle},
		{Key: "idleSessions", Value: showIdle || mode == Transactions}, // 비활성 트랜잭션은 idle 세션으로 나타난다
	}}}}
	match := func(d bson.D) { pipeline = append(pipeline, bson.D{{Key: "$match", Value: d}}) }
	switch mode {
	case Transactions: // retryable write에도 transaction 필드가 있으므로 autocommit: false만 고른다
		match(bson.D{{Key: "transaction.parameters.autocommit", Value: false}})
	case Locks:
		match(bson.D{{Key: "$or", Value: bson.A{
			bson.D{{Key: "waitingForLock", Value: true}},
			bson.D{{Key: "waitingForLatch", Value: bson.D{{Key: "$exists", Value: true}}}},
			bson.D{{Key: "waitingForFlowControl", Value: true}},
		}}})
	}
	r, err := c.runner()
	if err != nil {
		return nil, err
	}
	rows, err := r.list(ctx, "admin", bson.D{{Key: "aggregate", Value: 1}, {Key: "pipeline", Value: pipeline}, {Key: "cursor", Value: bson.D{}}})
	if err != nil {
		return nil, collectError{"$currentOp failed", err}
	}
	// innotop이 자기 자신을 숨기듯 우리 모니터링 연결은 숨긴다.
	return slices.DeleteFunc(grid.MapRows(rows, newOp), func(o Op) bool { return o.App == AppName }), nil
}

func (c *Collector) replStatus(ctx context.Context, oplog bool) *ReplStatus {
	d, err := c.command(ctx, "admin", cmd("replSetGetStatus"))
	if err != nil {
		return &ReplStatus{Err: shortErr(err)}
	}
	r := newReplStatus(d)
	if oplog {
		if first := c.oplogEnd(ctx, 1); first != nil { // 권한이 없으면 두 번 묻지 않는다
			if last := c.oplogEnd(ctx, -1); last != nil {
				secs := float64(last.T) - float64(first.T)
				r.OplogWindow = &secs
			}
		}
	}
	return r
}

// oplogEnd는 가장 오래된(1) 또는 가장 최근(-1) oplog 항목의 시각이다. 읽을 수 없으면 nil.
func (c *Collector) oplogEnd(ctx context.Context, order int) *bson.Timestamp {
	rows, err := c.run.list(ctx, "local", bson.D{
		{Key: "find", Value: "oplog.rs"}, {Key: "projection", Value: bson.D{{Key: "ts", Value: 1}}},
		{Key: "sort", Value: bson.D{{Key: "$natural", Value: order}}}, {Key: "limit", Value: 1}, {Key: "singleBatch", Value: true},
	})
	if err != nil || len(rows) == 0 {
		return nil
	}
	if ts, ok := rows[0].Get("ts").(bson.Timestamp); ok {
		return &ts
	}
	return nil
}

func (c *Collector) dbStats(ctx context.Context) ([]DBStat, error) {
	if c.dbs != nil && time.Since(c.dbsAt) < dbStatsCache {
		return c.dbs, nil
	}
	list, err := c.command(ctx, "admin", bson.D{{Key: "listDatabases", Value: 1}, {Key: "nameOnly", Value: true}})
	if err != nil {
		return nil, collectError{"listDatabases failed", err}
	}
	dbs := docs(list.Get("databases"))
	out := []DBStat{}
	for _, d := range dbs[:min(maxDatabases, len(dbs))] {
		name, ok := d.Get("name").(string)
		if !ok {
			continue
		}
		stats, err := c.command(ctx, name, cmd("dbStats"))
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			name += " (error: " + shortErr(err) + ")"
		}
		out = append(out, DBStat{name, stats})
	}
	c.dbs, c.dbsAt = out, time.Now()
	return out, nil
}

func (c *Collector) Kill(ctx context.Context, t grid.KillTarget) (string, error) {
	command, note := bson.D{{Key: "killOp", Value: 1}, {Key: "op", Value: t.Data}}, "killOp sent for opid "+compact(t.Data)
	if t.What == "session" {
		command, note = bson.D{{Key: "killSessions", Value: bson.A{toBSON(t.Data)}}}, "killSessions sent (transaction will be aborted)"
	}
	if _, err := c.command(ctx, "admin", command); err != nil {
		return "", errors.New(shortErr(err))
	}
	return note, nil
}

// members는 레플리카셋의 데이터 멤버마다 직접 접속할 주소다. 레플리카셋이 아니면 nil.
// hello는 권한 없이도 실행되며 프라이머리를 찾을 필요도 없다.
func (c *Collector) members(ctx context.Context) (hosts []string, opts []ConnectOpts, err error) {
	d, err := c.command(ctx, "admin", cmd("hello"))
	if err != nil || str(d, "setName") == "" {
		return nil, nil, err
	}
	var extra [][2]string
	if strings.HasPrefix(c.opts.URI, srvPrefix) { // SRV는 TLS가 기본이고 authSource가 TXT 레코드에 있을 수 있다
		extra = append(extra, [2]string{"tls", "true"})
		if cs, err := parseURI(c.opts.URI); err == nil && cs.AuthSourceSet && c.opts.AuthDB == "" {
			extra = append(extra, [2]string{"authSource", cs.AuthSource})
		}
	}
	for _, list := range []string{"hosts", "passives"} {
		names, _ := d.Get(list).([]any)
		for _, h := range names {
			o, host := c.opts, compact(h)
			o.NoDirect = false
			if o.URI, err = memberURI(c.opts.URI, host, extra...); err != nil {
				return nil, nil, err
			}
			hosts, opts = append(hosts, host), append(opts, o)
		}
	}
	return hosts, opts, nil
}
