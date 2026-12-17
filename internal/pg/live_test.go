package pg

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"

	"github.com/jackc/pgx/v5/pgconn"
)

// 실서버 테스트. POSTGRESQLTOP_TEST_DSN이 없으면 건너뛴다.
//
//	POSTGRESQLTOP_TEST_DSN="postgresql://postgres:pw@localhost:5432/postgres" go test ./internal/pg -run Live -v
//
// 일반 테이블(postgresqltop_live_<pid>)을 만들고 끝나면 지운다.

func liveOpts(t *testing.T) ConnectOpts {
	dsn := os.Getenv("POSTGRESQLTOP_TEST_DSN")
	if dsn == "" {
		t.Skip("POSTGRESQLTOP_TEST_DSN not set")
	}
	a := mustAddr(t, dsn)
	return ConnectOpts{Host: a.host, Port: a.port, User: a.user, Password: a.password, DBName: a.dbname, SSLMode: a.sslmode, Params: a.params}
}

func liveClient(t *testing.T, o ConnectOpts) *pgconn.PgConn {
	o.Params = map[string]string{"application_name": "live-client"}
	c, err := openConn(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, c, "SET lock_timeout = 0; SET statement_timeout = 0")
	t.Cleanup(func() { closeConn(c) })
	return c
}

func mustExec(t *testing.T, c *pgconn.PgConn, sql string) []*grid.Doc {
	t.Helper()
	rows, err := query(context.Background(), c, sql)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return rows
}

func TestLiveAllModes(t *testing.T) {
	c := NewCollector(liveOpts(t))
	defer c.Close()
	for _, m := range Spec.Modes {
		snap, err := c.Collect(context.Background(), m.Key, true)
		if err != nil {
			t.Errorf("%s: %v", m.Title, err)
			continue
		}
		if s := snap.(*Snapshot); s.status.Num("now") <= 0 || s.status.Get("db", "commits") == nil {
			t.Errorf("%s: %s", m.Title, grid.Pretty(s.status))
		}
	}
}

func TestLiveBlockingAndKill(t *testing.T) {
	o, ctx := liveOpts(t), context.Background()
	table := fmt.Sprintf("postgresqltop_live_%d", os.Getpid())
	setup, holder, waiter, slow := liveClient(t, o), liveClient(t, o), liveClient(t, o), liveClient(t, o)
	mustExec(t, setup, fmt.Sprintf("CREATE TABLE %s (id int PRIMARY KEY, v int); INSERT INTO %s VALUES (1, 0)", table, table))
	defer mustExec(t, setup, "DROP TABLE "+table)
	mustExec(t, holder, fmt.Sprintf("BEGIN; UPDATE %s SET v = v + 1 WHERE id = 1", table))
	head, blocked := int64(holder.PID()), int64(waiter.PID())

	updated := make(chan error, 1)
	go func() {
		_, err := query(ctx, waiter, fmt.Sprintf("UPDATE %s SET v = v + 10 WHERE id = 1", table))
		updated <- err
	}()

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
	waitFor := func(what string, f func() bool) {
		t.Helper()
		for range 50 {
			if f() {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("timed out: ", what)
	}
	app := newApp("live")
	waitFor("blocked session", func() bool {
		app.Mode = Locks
		app.Cur().Apply(collect(Locks))
		for _, r := range app.Table().Rows {
			if r.Cells[0].Num == float64(blocked) {
				return r.Cells[1].Text == fmt.Sprint(head) && r.Cells[5].Text == "Lock:transactionid" && r.Cells[7].Text == "ShareLock"
			}
		}
		return false
	})
	found := false
	for _, x := range collect(Transactions).txns {
		found = found || x.PID == head && x.idle() && x.XID != ""
	}
	if !found {
		t.Error("holder is not shown as idle in transaction")
	}

	// 머리를 terminate하면 막힌 세션이 풀린다 (holder의 변경은 롤백)
	msg, err := c.Kill(ctx, grid.KillTarget{ID: head, Action: "terminate", What: "transaction"})
	if err != nil || !strings.Contains(msg, "terminated") {
		t.Fatal(msg, err)
	}
	if err := <-updated; err != nil {
		t.Fatal(err)
	}
	if v := mustExec(t, setup, "SELECT v FROM "+table)[0].Num("v"); v != 10 {
		t.Error(v)
	}

	// cancel: 쿼리만 취소되고 연결은 남는다
	slept := make(chan error, 1)
	go func() { _, err := query(ctx, slow, "SELECT pg_sleep(15)"); slept <- err }()
	waitFor("slow query", func() bool {
		for _, s := range collect(Queries).sessions {
			if s.PID == int64(slow.PID()) && s.Active {
				return true
			}
		}
		return false
	})
	if msg, err := c.Kill(ctx, grid.KillTarget{ID: int64(slow.PID()), Action: "cancel"}); err != nil || !strings.Contains(msg, "cancelled") {
		t.Fatal(msg, err)
	}
	if err := <-slept; sqlState(err) != "57014" {
		t.Error(err)
	}
	mustExec(t, slow, "SELECT 1")

	// 수집 연결이 끊겨도 다음 수집 때 다시 접속한다
	mustExec(t, setup, fmt.Sprintf("SELECT pg_terminate_backend(%d)", c.conn.PID()))
	time.Sleep(200 * time.Millisecond)
	if _, err := c.Collect(ctx, Queries, false); err == nil {
		t.Error("expected an error on the terminated connection")
	}
	collect(Queries)
}

func TestLivePasswordPrompt(t *testing.T) {
	o := liveOpts(t)
	real := core.Deref(o.Password)
	if real == "" {
		t.Skip("no password in DSN")
	}
	t.Setenv("PGPASSWORD", "")
	t.Setenv("PGPASSFILE", "none")
	o.Password = nil
	c, asked := NewCollector(o), 0
	defer c.Close()
	pw := passwords(nil)
	pw.Prompt = func(string) (string, error) { asked++; return real, nil }
	if errs := core.Probe(context.Background(), []core.Prober{c}, []string{"db"}, pw); errs[0] != nil || asked != 1 {
		t.Errorf("asked %d: %v", asked, errs[0])
	}
}
