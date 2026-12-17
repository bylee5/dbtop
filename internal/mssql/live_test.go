package mssql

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

// 실서버 테스트. MSSQLTOP_TEST_SERVER가 없으면 건너뛴다.
//
//	MSSQLTOP_TEST_SERVER='localhost\SQLEXPRESS' go test ./internal/mssql -run Live -v
//	(SQL 인증: MSSQLTOP_TEST_USER / MSSQLTOP_TEST_PASSWORD)
//
// tempdb의 전역 임시 테이블만 만들고, 테스트가 직접 연 세션만 종료한다.

func liveOpts(t *testing.T) ConnectOpts {
	server := os.Getenv("MSSQLTOP_TEST_SERVER")
	if server == "" {
		t.Skip("MSSQLTOP_TEST_SERVER not set")
	}
	trust, pw := true, os.Getenv("MSSQLTOP_TEST_PASSWORD")
	return ConnectOpts{Server: server, User: os.Getenv("MSSQLTOP_TEST_USER"), Password: &pw, TrustCert: &trust}
}

func liveClient(t *testing.T, o ConnectOpts) (*conn, int64) {
	o.Options = "APP=live-client"
	c, err := openConn(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	// openConn은 모니터링용(READ UNCOMMITTED, 짧은 락 타임아웃)이므로 되돌린다.
	mustExec(t, c, "SET LOCK_TIMEOUT -1; SET TRANSACTION ISOLATION LEVEL READ COMMITTED")
	return c, int64(mustExec(t, c, "SELECT @@SPID AS spid")[0][0].Num("spid"))
}

func mustExec(t *testing.T, c *conn, sql string) [][]*grid.Doc {
	t.Helper()
	sets, err := c.query(context.Background(), sql)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return sets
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
		if s := snap.(*Snapshot); s.status.Num("ms_ticks") <= 0 || len(s.status.Doc("counters").Keys()) < 30 || len(s.status.Doc("waits").Keys()) == 0 {
			t.Errorf("%s: %s", m.Title, grid.Pretty(s.status))
		}
	}
	if t.Failed() {
		return
	}
	// 세션 설정이 수집 동안 유지되는가
	s := mustExec(t, c.conn, `SELECT @@LOCK_TIMEOUT AS lt, transaction_isolation_level AS iso, deadlock_priority AS dp, program_name AS app
		FROM sys.dm_exec_sessions WHERE session_id = @@SPID`)[0][0]
	if s.Num("lt") != 3000 || s.Num("iso") != 1 || s.Num("dp") != -5 || s.Str("app") != AppName {
		t.Error(grid.Pretty(s))
	}
}

func TestLiveBlockingAndKill(t *testing.T) {
	o, ctx := liveOpts(t), context.Background()
	table := fmt.Sprintf("##mssqltop_live_%d", os.Getpid())
	setup, _ := liveClient(t, o)
	holder, head := liveClient(t, o)
	waiter, blocked := liveClient(t, o)
	mustExec(t, setup, fmt.Sprintf("CREATE TABLE %s (id int PRIMARY KEY, v int); INSERT %s VALUES (1, 0)", table, table))
	mustExec(t, holder, fmt.Sprintf("BEGIN TRAN; UPDATE %s SET v = v + 1 WHERE id = 1", table)) // X 락을 쥔 채 idle

	type result struct {
		sets [][]*grid.Doc
		err  error
	}
	read := make(chan result, 1)
	go func() {
		sets, err := waiter.query(ctx, "SELECT v FROM "+table+" WHERE id = 1")
		read <- result{sets, err}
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
	app := core.NewApp(Spec, []string{"live"}, Locks, 1, false)
	found := false
	for i := 0; i < 50 && !found; i++ {
		time.Sleep(100 * time.Millisecond)
		app.Cur().Apply(collect(Locks))
		for _, r := range app.Table().Rows {
			if r.Cells[0].Num == float64(blocked) {
				found = r.Cells[1].Text == fmt.Sprint(head) && strings.HasPrefix(r.Cells[5].Text, "LCK_M_") && r.Cells[7].Text == "S"
			}
		}
	}
	if !found {
		t.Fatalf("blocked session is not shown:\n%s", app.Table().TSV(true))
	}
	found = false
	for _, x := range collect(Transactions).txns {
		found = found || x.SPID == head && !x.Active && strings.Contains(x.DBs, "tempdb") && x.LogBytes > 0
	}
	if !found {
		t.Error("holder is not shown as idle in transaction")
	}
	found = false
	for _, s := range collect(Queries).sessions {
		found = found || s.SPID == blocked && s.BlockedBy == head
	}
	if !found {
		t.Error("blocked request is not in Q")
	}

	// 머리를 KILL하면 막힌 세션이 풀리고 원래 값(롤백)을 읽는다
	if msg, err := c.Kill(ctx, grid.KillTarget{ID: head, What: "transaction"}); err != nil || !strings.Contains(msg, "KILL") {
		t.Fatal(msg, err)
	}
	if r := <-read; r.err != nil || r.sets[0][0].Num("v") != 0 {
		t.Error(r)
	}

	// 일반 SQL 오류는 연결을 유지한다
	before := c.conn
	if _, err := c.query(ctx, "x", "SELECT * FROM no_such_table"); err == nil || !strings.Contains(err.Error(), "(208)") || c.conn != before {
		t.Error(err)
	}
	if _, err := c.Kill(ctx, grid.KillTarget{ID: 32000}); err == nil || c.conn != before {
		t.Error("killing a missing session:", err)
	}
	// 수집 연결이 끊겨도 다음 수집 때 다시 접속한다
	spid := mustExec(t, c.conn, "SELECT @@SPID AS s")[0][0].Num("s")
	mustExec(t, setup, fmt.Sprintf("KILL %.0f", spid))
	time.Sleep(300 * time.Millisecond)
	if _, err := c.Collect(ctx, Queries, false); err == nil {
		t.Error("expected an error on the killed connection")
	}
	collect(Queries)
}

func TestLiveProtocols(t *testing.T) {
	o := liveOpts(t)
	for _, encrypt := range []string{"mandatory", "no"} {
		o.Encrypt = encrypt
		c, err := openConn(context.Background(), o)
		if err != nil {
			t.Fatal(encrypt, err)
		}
		d := mustExec(t, c, "SELECT net_transport, encrypt_option, auth_scheme FROM sys.dm_exec_connections WHERE session_id = @@SPID")[0][0]
		t.Log(encrypt, d.Str("net_transport"), d.Str("encrypt_option"), d.Str("auth_scheme"))
		if want := map[string]string{"mandatory": "TRUE", "no": "FALSE"}[encrypt]; d.Str("encrypt_option") != want {
			t.Errorf("%s: %s", encrypt, grid.Pretty(d))
		}
		c.Close()
	}
	// 취소와 시간 제한이 바로 듣는가. 공유 메모리로 접속해 -race로 돌리면 go-mssqldb 안의 경합이 보고된다
	// (취소할 때 읽기/쓰기 시한을 잠금 없이 다시 쓴다). TCP에서는 나오지 않는다.
	c, _ := liveClient(t, o)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := c.query(ctx, "WAITFOR DELAY '00:00:10'"); err == nil || time.Since(start) > 3*time.Second {
		t.Error(err, time.Since(start))
	}
}
