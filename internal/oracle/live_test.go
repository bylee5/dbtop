package oracle

import (
	"context"
	dbsql "database/sql"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"

	go_ora "github.com/sijms/go-ora/v2"
)

// 실서버 테스트. ORACLETOP_TEST_SERVER가 없으면 건너뛴다.
//
//	ORACLETOP_TEST_SERVER='oracle://system:pw@localhost:1521/FREE' go test ./internal/oracle -run Live -v
//
// 접속한 사용자의 스키마에 테이블을 하나 만들었다 지우고, 테스트가 직접 연 세션만 종료한다.
// 사용자에게 CREATE TABLE, ALTER SYSTEM, SELECT_CATALOG_ROLE 권한이 있어야 한다.

func liveOpts(t *testing.T) ConnectOpts {
	server := os.Getenv("ORACLETOP_TEST_SERVER")
	if server == "" {
		t.Skip("ORACLETOP_TEST_SERVER not set")
	}
	a, err := parseAddress(server)
	if err != nil {
		t.Fatal(err)
	}
	return ConnectOpts{Host: a.host, Port: a.port, Service: a.service, SID: a.sid, User: a.user, Password: a.password, Role: a.role, Options: a.options}
}

// client는 모니터링 대상이 되는 일반 세션이다.
type client struct {
	t           *testing.T
	db          *dbsql.DB
	c           *dbsql.Conn
	sid, serial int64
}

func liveClient(t *testing.T, o ConnectOpts) *client {
	t.Helper()
	o.program = "live-client"
	// 느린 디스크에서는 DDL이 모니터링용 제한 시간보다 오래 걸릴 수 있다
	connector, err := go_ora.NewDriver().OpenConnector(strings.Replace(o.url(), "&TIMEOUT=20", "&TIMEOUT=120", 1))
	if err != nil {
		t.Fatal(err)
	}
	db := dbsql.OpenDB(connector)
	t.Cleanup(func() { db.Close() })
	c, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	x := &client{t: t, db: db, c: c}
	t.Cleanup(func() { c.Close() })
	if err := c.QueryRowContext(context.Background(),
		"SELECT sid, serial# FROM v$session WHERE sid = SYS_CONTEXT('USERENV', 'SID')").Scan(&x.sid, &x.serial); err != nil {
		t.Fatal(err)
	}
	return x
}

func (x *client) exec(sql string) {
	x.t.Helper()
	if _, err := x.c.ExecContext(context.Background(), sql); err != nil {
		x.t.Fatalf("%s: %v", sql, err)
	}
}

// statNames는 metrics.sql의 IN 목록에 적힌 이름이다.
func statNames() map[string][]string {
	out := map[string][]string{}
	for _, part := range strings.Split(sql("metrics"), "UNION ALL") {
		kind := regexp.MustCompile(`SELECT '(\w+)'`).FindStringSubmatch(part)
		_, list, ok := strings.Cut(part, " IN (")
		if kind == nil || !ok || kind[1] == "sess" {
			continue
		}
		list, _, _ = strings.Cut(list+")", "')")
		for _, m := range regexp.MustCompile(`'([^']+)'?`).FindAllStringSubmatch(list, -1) {
			if strings.Trim(m[1], ", \n") != "" {
				out[kind[1]] = append(out[kind[1]], m[1])
			}
		}
	}
	return out
}

func TestLiveAllModes(t *testing.T) {
	c := NewCollector(liveOpts(t))
	defer c.Close()
	app := core.NewApp(Spec, []string{"live"}, Queries, 1, false)
	for _, idle := range []bool{false, true} {
		app.ShowIdle = idle
		for _, m := range Spec.Modes {
			for range 2 {
				start := time.Now()
				snap, err := c.Collect(context.Background(), m.Key, idle)
				if err != nil {
					t.Fatalf("%s: %v", m.Title, err)
				}
				app.Mode = m.Key
				app.Cur().Apply(snap)
				t.Logf("%s idle=%v %v", m.Title, idle, time.Since(start).Round(time.Millisecond))
			}
			tb := app.Table()
			if m.Key != Queries && m.Key != Transactions && m.Key != Locks && m.Key != Replication && len(tb.Rows) == 0 && idle {
				t.Errorf("%s: no rows", m.Title)
			}
			text := tb.TSV(true)
			t.Logf("%s\n%s", tb.Title, text[:min(len(text), 3000)])
		}
	}
	st := app.Cur().(*server)
	t.Log(strings.Join(header(st), "\n"))
	for kind, names := range statNames() {
		if st.status.Str("container") != "CDB$ROOT" && (kind == "limit" || kind == "max") {
			continue // PDB에서는 v$resource_limit가 비어 있다
		}
		for _, n := range names {
			if st.status.OptNum(kind, n) == nil && !strings.HasPrefix(n, "cell ") {
				t.Errorf("%s: '%s' does not exist on this server", kind, n)
			}
		}
	}
	for _, e := range []string{"log file sync", "db file sequential read"} {
		if st.status.Get("waits", e) == nil {
			t.Errorf("no wait event %s", e)
		}
	}
	for _, s := range st.sessions {
		if s.Raw.Str("program") == AppName {
			t.Error("our own session is shown")
		}
	}
	for _, q := range st.queries.Rows {
		if strings.Contains(q.Row.Text, "/* oracletop */") {
			t.Error("our own SQL is shown:", q.Row.Text)
		}
	}
}

func TestLiveBlocking(t *testing.T) {
	o, ctx := liveOpts(t), context.Background()
	table := fmt.Sprintf("ORACLETOP_LIVE_%d", os.Getpid())
	setup, holder, waiter := liveClient(t, o), liveClient(t, o), liveClient(t, o)
	setup.exec("CREATE TABLE " + table + " (id NUMBER PRIMARY KEY, v NUMBER, pad VARCHAR2(100))")
	defer setup.exec("DROP TABLE " + table + " PURGE")
	setup.exec("INSERT INTO " + table + " VALUES (1, 0, 'x')")

	c := NewCollector(o)
	defer c.Close()
	collect := func(mode byte) *Snapshot {
		t.Helper()
		s, err := c.Collect(ctx, mode, false)
		if err != nil {
			t.Fatal(err)
		}
		return s.(*Snapshot)
	}
	app := core.NewApp(Spec, []string{"live"}, Locks, 1, false)
	// 1000자가 넘고 줄바꿈과 한글이 있는 문장도 전체가 보여야 한다
	long := "UPDATE " + table + "\n   SET v = v + 1 /* " + strings.Repeat("긴 문장 ", 600) + "*/\n WHERE id = 1"

	block := func() (tx *dbsql.Tx, done chan error) {
		t.Helper()
		tx, err := holder.c.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, "UPDATE "+table+" SET v = 100 WHERE id = 1"); err != nil {
			t.Fatal(err)
		}
		done = make(chan error, 1)
		go func() { _, err := waiter.c.ExecContext(ctx, long); done <- err }()
		for range 100 {
			time.Sleep(100 * time.Millisecond)
			app.Cur().Apply(collect(Locks))
			for _, r := range app.Table().Rows {
				if r.Cells[0].Num == float64(waiter.sid) {
					if r.Cells[2].Text == fmt.Sprint(holder.sid) && strings.HasPrefix(r.Cells[6].Text, "enq: TX") && r.Cells[7].Text == "X" &&
						strings.HasSuffix(r.Cells[8].Text, "."+table) {
						return tx, done
					}
				}
			}
		}
		t.Fatalf("blocked session is not shown:\n%s", app.Table().TSV(true))
		return nil, nil
	}
	finished := func(done chan error) error {
		t.Helper()
		select {
		case err := <-done:
			return err
		case <-time.After(20 * time.Second):
			t.Fatal("the waiter did not finish")
			return nil
		}
	}

	tx, done := block()
	t.Logf("\n%s", app.Table().TSV(true)[:400])
	found := false
	for _, x := range collect(Transactions).txns {
		if x.SID == holder.sid {
			found = true
			if x.State != "IDLE" || x.UndoBytes <= 0 || x.UndoRecords != 1 || x.Blocking != 1 || x.Serial != holder.serial {
				t.Errorf("%+v", x)
			}
		}
	}
	if !found {
		t.Error("holder is not shown as idle in transaction")
	}
	found = false
	q := collect(Queries)
	for _, s := range q.sessions {
		if s.SID == waiter.sid {
			found = true
			if s.Blocker != fmt.Sprint(holder.sid) || s.Command != "UPDATE" || s.Raw.Str("sql_text") != long {
				got := s.Raw.Str("sql_text")
				t.Errorf("%+v\n%d bytes, want %d: …%q", s, len(got), len(long), got[max(0, len(got)-60):])
			}
		}
	}
	if !found {
		t.Error("blocked session is not in Q")
	}
	if newGauges(q.status).blocked < 1 || newGauges(q.status).txns < 1 {
		t.Error(grid.Pretty(q.status.Doc("sess")))
	}

	// 막힌 SQL만 취소한다: 세션은 살아 있고, 막고 있던 트랜잭션은 그대로다
	cancel := grid.KillTarget{ID: waiter.sid, Data: killData{waiter.serial, 1}, Action: actionCancel}
	if msg, err := c.Kill(ctx, cancel); err != nil || !strings.Contains(msg, "cancelled") {
		t.Fatal(msg, err)
	}
	if err := finished(done); errorCode(err) != 1013 {
		t.Error("cancelled statement:", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Error(err)
	}

	// SERIAL#이 다르면 (SID가 재사용되면) 종료하지 않는다
	before := c.conn
	if msg, err := c.Kill(ctx, grid.KillTarget{ID: holder.sid, Data: killData{holder.serial + 1, 1}}); err == nil || c.conn != before {
		t.Error("killed another session:", msg, err)
	}

	// 머리를 종료하면 막힌 세션이 풀리고, 머리의 변경은 롤백된다
	tx, done = block()
	defer tx.Rollback() // 끝내지 않으면 연결을 닫을 때 기다린다
	if msg, err := c.Kill(ctx, grid.KillTarget{ID: holder.sid, What: "transaction", Data: killData{serial: holder.serial}}); err != nil {
		t.Fatal(msg, err)
	} else {
		t.Log(msg)
	}
	if err := finished(done); err != nil {
		t.Error(err)
	}
	var v int
	if err := setup.c.QueryRowContext(ctx, "SELECT v FROM "+table).Scan(&v); err != nil || v != 1 {
		t.Error(v, err)
	}
}

func TestLiveConnection(t *testing.T) {
	o, ctx := liveOpts(t), context.Background()
	c := NewCollector(o)
	defer c.Close()
	if err := c.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	// 일반 SQL 오류는 연결을 유지한다
	before := c.conn
	if _, err := c.query(ctx, "x", "SELECT * FROM no_such_table"); err == nil || !strings.Contains(err.Error(), "ORA-00942") || strings.Contains(err.Error(), "http") || c.conn != before {
		t.Error(err)
	}
	// 수집 연결이 끊겨도 다음 수집 때 다시 접속한다
	me, err := c.query(ctx, "x", "SELECT sid, serial# AS serial FROM v$session WHERE sid = SYS_CONTEXT('USERENV', 'SID')")
	if err != nil {
		t.Fatal(err)
	}
	killer := NewCollector(o)
	defer killer.Close()
	if _, err := killer.Kill(ctx, grid.KillTarget{ID: int64(me[0].Num("sid")), Data: killData{serial: int64(me[0].Num("serial"))}}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Collect(ctx, Queries, false); err == nil {
		t.Error("expected an error on the killed connection")
	} else {
		t.Log(err)
	}
	if _, err := c.Collect(ctx, Queries, false); err != nil {
		t.Error("reconnect:", err)
	}
	// 취소가 바로 듣는가
	short, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	start := time.Now()
	_, err = c.query(short, "x", "SELECT COUNT(*) FROM v$parameter a, v$parameter b, v$parameter c, v$parameter d")
	if err == nil || !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 4*time.Second {
		t.Error(err, time.Since(start))
	}
	t.Log(err, time.Since(start))
	if _, err := c.Collect(ctx, Queries, false); err != nil {
		t.Error("collect after a timeout:", err)
	}
	// 네이티브 암호화
	enc := o
	enc.Options = append([][2]string{{"ENCRYPTION", "required"}, {"DATA INTEGRITY", "required"}}, o.Options...)
	ec := NewCollector(enc)
	defer ec.Close()
	rows, err := ec.query(ctx, "x", "SELECT network_service_banner AS b FROM v$session_connect_info WHERE sid = SYS_CONTEXT('USERENV', 'SID')")
	banners := ""
	for _, r := range rows {
		banners += r.Str("b") + "\n"
	}
	if err != nil || !regexp.MustCompile(`AES\d+ Encryption`).MatchString(banners) || !regexp.MustCompile(`SHA\d+ Crypto`).MatchString(banners) {
		t.Error("native encryption:", banners, err)
	}
	// 잘못된 비밀번호와 서비스
	for want, change := range map[string]func(*ConnectOpts){
		"ORA-01017": func(o *ConnectOpts) { p := "wrong-password"; o.Password = &p; o.User = "oracletop_nobody" },
		"ORA-12514": func(o *ConnectOpts) { o.Service = "no_such_service" },
	} {
		bad := o
		change(&bad)
		err := NewCollector(bad).Ping(ctx)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), core.Deref(bad.Password)) {
			t.Error(want, err)
		}
		t.Log(friendlyError("db", err))
	}
}

// TestLiveStandbySQL은 주 DB에서는 쓰이지 않는 쿼리도 이 버전에서 실행되는지 본다 (결과는 비어 있을 수 있다).
func TestLiveStandbySQL(t *testing.T) {
	c := NewCollector(liveOpts(t))
	defer c.Close()
	for _, name := range []string{"dests", "dgstats", "dgprocess", "instances", "fra"} {
		rows, err := c.query(context.Background(), name, sql(name))
		if err != nil || name == "instances" && len(rows) != 1 {
			t.Error(name, len(rows), err)
		}
		for _, r := range rows {
			t.Logf("%s\n%s", name, grid.Pretty(r))
		}
	}
}
