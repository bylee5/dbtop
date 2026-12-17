package mysql

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

// 실서버 테스트. MYSQLTOP_TEST_SERVER가 없으면 건너뛴다.
//
//	MYSQLTOP_TEST_SERVER=mysql://root:pw@127.0.0.1:3306 go test ./internal/mysql -run Live -v
//
// 스키마 mysqltop_live_<pid>를 만들었다가 지우고, 테스트가 직접 연 세션만 종료한다.

func liveOpts(t *testing.T) ConnectOpts {
	spec := os.Getenv("MYSQLTOP_TEST_SERVER")
	if spec == "" {
		t.Skip("MYSQLTOP_TEST_SERVER not set")
	}
	a, err := parseAddress(spec)
	if err != nil {
		t.Fatal(err)
	}
	return ConnectOpts{Host: a.host, Port: a.port, Socket: a.socket, User: a.user, Password: a.password, SSLMode: a.tls.mode, SSLCA: a.tls.ca}
}

func liveClient(t *testing.T, o ConnectOpts) (*conn, int64) {
	t.Helper()
	c, err := openConn(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	mustExec(t, c, "SET SESSION lock_wait_timeout = 600") // openConn은 모니터링용으로 줄여 둔다
	return c, int64(mustExec(t, c, "SELECT CONNECTION_ID() AS id")[0][0].Num("id"))
}

func mustExec(t *testing.T, c *conn, sql string) [][]*grid.Doc {
	t.Helper()
	sets, err := c.query(context.Background(), sql)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return sets
}

func background(c *conn, sql string) chan error {
	done := make(chan error, 1)
	go func() { _, err := c.query(context.Background(), sql); done <- err }()
	return done
}

type liveMonitor struct {
	t   *testing.T
	c   *Collector
	app *core.App
}

func (m *liveMonitor) collect(mode byte) *Snapshot {
	m.t.Helper()
	s, err := m.c.Collect(context.Background(), mode, false)
	if err != nil {
		m.t.Fatal(err)
	}
	if e := s.(*Snapshot).err; e != "" {
		m.t.Errorf("%c: %s", mode, e)
	}
	return s.(*Snapshot)
}

// waitRow는 mode의 표에서 ID 칸이 id이고 ok인 줄이 나올 때까지 기다린다.
func (m *liveMonitor) waitRow(mode byte, id int64, ok func(cells []string) bool) {
	m.t.Helper()
	m.app.Mode = mode
	for range 50 {
		m.app.Cur().Apply(m.collect(mode))
		for _, r := range m.app.Table().Rows {
			cells := make([]string, len(r.Cells))
			for i, c := range r.Cells {
				cells[i] = c.Text
			}
			if r.Cells[0].Num == float64(id) && ok(cells) {
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	m.t.Fatalf("thread %d is not shown as expected:\n%s", id, m.app.Table().TSV(true))
}

func newLive(t *testing.T) (m *liveMonitor, o ConnectOpts, db string) {
	o = liveOpts(t)
	m = &liveMonitor{t, NewCollector(o), core.NewApp(Spec, []string{"live"}, Locks, 1, false)}
	db = fmt.Sprintf("mysqltop_live_%d", os.Getpid())
	setup, _ := liveClient(t, o)
	mustExec(t, setup, strings.ReplaceAll("DROP DATABASE IF EXISTS %; CREATE DATABASE %; CREATE TABLE %.t (id int PRIMARY KEY, v int) ENGINE=InnoDB; "+
		"INSERT INTO %.t VALUES (1, 0), (2, 0)", "%", db))
	t.Cleanup(func() { mustExec(t, setup, "DROP DATABASE "+db) }) // Cleanup은 역순이라 테스트 세션이 모두 닫힌 뒤에 지운다
	t.Cleanup(m.c.Close)
	return m, o, db
}

func TestLiveAllModes(t *testing.T) {
	m, _, db := newLive(t)
	for _, mode := range Spec.Modes {
		s := m.collect(mode.Key)
		if len(s.status.doc.Doc("status").Keys()) < 200 || s.status.varNum("max_connections") == 0 || s.status.doc.Num("ts") <= 0 {
			t.Errorf("%s: %s", mode.Title, grid.Pretty(s.status.doc))
		}
		if mode.Key == Schemas && !strings.Contains(fmt.Sprint(s.schemas), db) {
			t.Error("schema is not listed")
		}
	}
	r := mustExec(t, m.c.conn, "SELECT @@lock_wait_timeout AS w, CAST('2024-01-02 03:04:05' AS DATETIME) AS d, 1.5 AS n, X'ff' AS b, "+
		"18446744073709551615 AS u, '한글' AS s")[0][0]
	if b, ok := r.Get("b").([]byte); r.Num("w") != 5 || r.Time("d").Hour() != 3 || r.Get("n") != grid.Decimal(1.5) || !ok || len(b) != 1 ||
		r.Get("u") != "18446744073709551615" || r.Str("s") != "한글" {
		t.Error(grid.Pretty(r))
	}
}

func TestLiveRowLockAndKill(t *testing.T) {
	m, o, db := newLive(t)
	holder, head := liveClient(t, o)
	w1, first := liveClient(t, o)
	w2, second := liveClient(t, o)
	update := fmt.Sprintf("UPDATE %s.t SET v = v + 1 WHERE id = 1", db)
	mustExec(t, holder, "BEGIN; "+update)
	done1 := background(w1, update)
	m.waitRow(Locks, first, func(c []string) bool {
		return c[1] == fmt.Sprint(head) && c[3] == "row" && strings.Contains(c[6], db+".t (PRIMARY)")
	})
	done2 := background(w2, update)
	// 먼저 기다리는 스레드가 아니라 락을 가진 스레드가 원인으로 보여야 한다
	m.waitRow(Locks, second, func(c []string) bool { return strings.HasPrefix(c[1], fmt.Sprint(head)) })
	m.waitRow(Transactions, head, func(c []string) bool { return c[2] == "IDLE" && c[7] == "1" })
	m.waitRow(Queries, first, func(c []string) bool { return c[9] == update && c[7] != "" })

	ctx := context.Background()
	if msg, err := m.c.Kill(ctx, grid.KillTarget{ID: first, What: "connection", Action: "query"}); err != nil || !strings.HasPrefix(msg, "KILL QUERY") {
		t.Fatal(msg, err)
	}
	if err := <-done1; errorNumber(err) != 1317 { // 문장만 중단되고
		t.Error(err)
	}
	mustExec(t, w1, "SELECT 1") // 연결은 남는다
	if msg, err := m.c.Kill(ctx, grid.KillTarget{ID: head, What: "transaction", Action: "connection"}); err != nil ||
		!strings.HasPrefix(msg, fmt.Sprintf("KILL %d", head)) {
		t.Fatal(msg, err)
	}
	if err := <-done2; err != nil {
		t.Error(err)
	}
	if v := mustExec(t, w1, "SELECT v FROM "+db+".t WHERE id = 1")[0][0].Num("v"); v != 1 { // 머리의 변경은 롤백됐다
		t.Error(v)
	}

	// 일반 SQL 오류는 연결을 유지한다
	before := m.c.conn
	if _, err := m.c.query(ctx, "x", "SELECT * FROM "+db+".nope"); errorNumber(err) != 1146 || m.c.conn != before {
		t.Error(err)
	}
	if _, err := m.c.Kill(ctx, grid.KillTarget{ID: 1 << 31}); err == nil || m.c.conn != before {
		t.Error("killing a missing thread:", err)
	}
	// 수집 연결이 끊겨도 다음 수집 때 다시 접속한다
	mustExec(t, w1, fmt.Sprintf("KILL %d", m.c.myID))
	time.Sleep(200 * time.Millisecond)
	if _, err := m.c.Collect(ctx, Queries, false); err == nil {
		t.Error("expected an error on the killed connection")
	}
	m.collect(Queries)
}

func TestLiveMetadataLocks(t *testing.T) {
	m, o, db := newLive(t)
	reader, head := liveClient(t, o)
	alter, ddl := liveClient(t, o)
	late, waiter := liveClient(t, o)
	mustExec(t, reader, "BEGIN; SELECT * FROM "+db+".t")
	done1 := background(alter, "ALTER TABLE "+db+".t ADD COLUMN c int")
	m.waitRow(Locks, ddl, func(c []string) bool { return c[1] == fmt.Sprint(head) && c[3] == "MDL" && c[4] == "EXCLUSIVE" })
	done2 := background(late, "SELECT * FROM "+db+".t")
	m.waitRow(Locks, waiter, func(c []string) bool { return c[1] == fmt.Sprint(ddl) && strings.HasPrefix(c[0], "    └ ") })
	mustExec(t, reader, "COMMIT")
	if e1, e2 := <-done1, <-done2; e1 != nil || e2 != nil {
		t.Error(e1, e2)
	}
}

func TestLiveDeadlock(t *testing.T) {
	m, o, db := newLive(t)
	a, _ := liveClient(t, o)
	b, idB := liveClient(t, o)
	q := func(id int) string { return fmt.Sprintf("UPDATE %s.t SET v = v + 1 WHERE id = %d", db, id) }
	mustExec(t, a, "BEGIN; "+q(1))
	mustExec(t, b, "BEGIN; "+q(2))
	done := background(a, q(2))
	time.Sleep(300 * time.Millisecond)
	_, errB := b.query(context.Background(), q(1))
	errA := <-done
	if (errorNumber(errA) == 1213) == (errorNumber(errB) == 1213) {
		t.Fatal(errA, errB)
	}
	d := m.collect(Deadlocks).deadlock
	found := false
	for _, x := range d.Txns {
		found = found || x.Thread == idB && x.Query == q(1) && x.User == o.User && (x.No == d.Victim) == (errB != nil)
	}
	if !found {
		t.Errorf("%+v", d)
	}
}

func TestLiveTLS(t *testing.T) {
	o := liveOpts(t)
	for mode, encrypted := range map[string]bool{"DISABLED": false, "PREFERRED": true, "REQUIRED": true} {
		o.SSLMode = mode
		c, _ := liveClient(t, o)
		cipher := mustExec(t, c, "SHOW SESSION STATUS LIKE 'Ssl_cipher'")[0][0].Str("Value")
		if (cipher != "") != encrypted {
			t.Errorf("%s: cipher %q", mode, cipher)
		}
	}
	if o.SSLCA != "" {
		o.SSLMode = "VERIFY_CA"
		liveClient(t, o)
		return
	}
	for _, mode := range []string{"VERIFY_CA", "VERIFY_IDENTITY"} { // 자체 서명 인증서는 CA 없이 검증할 수 없다
		o.SSLMode = mode
		if c, err := openConn(context.Background(), o); err == nil {
			c.Close()
			t.Errorf("%s: connected without a CA", mode)
		} else if !strings.Contains(friendlyError("h", collectError{"cannot connect", err}), "--ssl-ca") {
			t.Error(err)
		}
	}
}
