package mysql

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"

	mysqldb "github.com/go-sql-driver/mysql"
)

// --- 주소, 설정 ---

func TestParseAddress(t *testing.T) {
	for spec, want := range map[string]string{
		"db1":                          "db1|3306||||",
		"monitor@db1:3307":             "db1|3307||monitor||",
		"a@b@db1":                      "db1|3306||a@b||",
		"root@/var/run/mysqld.sock":    "localhost|3306|/var/run/mysqld.sock|root||",
		"[::1]:3310":                   "::1|3310||||",
		"fe80::1":                      "fe80::1|3306||||",
		"mysql://root@/?socket=/tmp/s": "localhost|3306|/tmp/s|root||",
		"MariaDB://u@h/":               "h|3306||u||",
		"mysql://h?database=x":         "h|3306|||x|",
		"mysql://u:p%40s:s@db2:3308/shop?ssl-mode=verify-ca&ssl-ca=/ca&ssl_cert=c&ssl-key=k": "db2|3308||u|shop|VERIFY_CA /ca c k",
	} {
		a, err := parseAddress(spec)
		got := fmt.Sprintf("%s|%d|%s|%s|%s|%s", a.host, a.port, a.socket, a.user, a.database,
			strings.TrimSpace(strings.Join([]string{a.tls.mode, a.tls.ca, a.tls.cert, a.tls.key}, " ")))
		if err != nil || got != want {
			t.Errorf("%s: got %s want %s (%v)", spec, got, want, err)
		}
	}
	if a, _ := parseAddress("mysql://u:p%40s:s@h"); core.Deref(a.password) != "p@s:s" {
		t.Error("password", core.Deref(a.password))
	}
	for _, bad := range []string{"", "u@", "h:x", "h:", "h:0", "h:65536", "[::1", "mysql://", "mysql://h?bogus=1", "mysql://h?ssl-mode=maybe"} {
		if _, err := parseAddress(bad); err == nil {
			t.Errorf("%q: expected an error", bad)
		}
	}
	if _, err := parseAddress("mysql://u:secret@"); err == nil || strings.Contains(err.Error(), "secret") {
		t.Error("password in the message:", err)
	}
	if s := maskAddress("mysql://u:secret@h"); s != "mysql://u:***@h" {
		t.Error(s)
	}
}

func writeFile(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x.ini")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func passwords(env map[string]string, asked *int) *core.PasswordSource {
	return &core.PasswordSource{Service: AppName, Getenv: func(k string) string { return env[k] },
		Prompt: func(string) (string, error) {
			if asked != nil {
				*asked++
			}
			return "typed", nil
		}, DefaultUser: core.OSUser}
}

const testINI = `
[defaults]
interval = 3
mode = l
user = monitor
ssl_mode = required
ssl_ca = /def/ca
default = prod

[server:db1]
server = db1.example.com:3307
groups = prod, web
password_env = DB1_PW

[server:db2]
server = admin@db2
groups = prod
expand = topology
ssl_mode = disabled
`

func TestConfigResolve(t *testing.T) {
	cfg, err := loadConfig(writeFile(t, testINI))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Mode != Locks || cfg.Interval != 3 || !strings.Contains(describe(cfg), "db1") {
		t.Errorf("%+v", cfg)
	}
	none := writeFile(t, "") // 이 PC의 ~/.my.cnf에 영향받지 않게
	get := func(cfg *config, names []string, cli cliAuth, env map[string]string, want string) []target {
		t.Helper()
		if cli.defaultsFile == "" {
			cli.defaultsFile = none
		}
		ts, err := resolve(names, nil, cfg, cli, passwords(env, nil))
		var got []string
		for _, x := range ts {
			o := x.opts
			got = append(got, fmt.Sprintf("%s=%s@%s:%d%s %s %s%s", x.label, o.User, o.Host, o.Port, o.Socket, core.Deref(o.Password), o.SSLMode,
				grid.When(x.expand, " expand")))
		}
		if err != nil || strings.Join(got, "; ") != want {
			t.Errorf("%v:\n got %s\nwant %s (%v)", names, strings.Join(got, "; "), want, err)
		}
		return ts
	}
	ts := get(cfg, nil, cliAuth{}, map[string]string{"DB1_PW": "s1", "MYSQLTOP_PASSWORD_DB2": "s2"},
		"db1=monitor@db1.example.com:3307 s1 REQUIRED; db2=admin@db2:3306 s2 DISABLED expand")
	if ts[0].opts.SSLCA != "/def/ca" {
		t.Error("ssl_ca")
	}
	y := "y"
	get(cfg, []string{"other:3310"}, cliAuth{user: "x", password: &y, expand: true}, nil, "other:3310=x@other:3310 y REQUIRED expand")
	get(cfg, []string{"db1"}, cliAuth{port: 4000, tls: tlsOpts{mode: "VERIFY_CA"}}, nil, "db1=monitor@db1.example.com:4000 typed VERIFY_CA")
	if _, err := resolve([]string{"@nope"}, nil, cfg, cliAuth{}, passwords(nil, nil)); err == nil {
		t.Error("unknown group")
	}

	cfg = &config{}
	env := map[string]string{"MYSQL_HOST": "h7", "MYSQL_TCP_PORT": "3399", "MYSQL_USER": "eu", "MYSQL_PWD": "ep"}
	get(cfg, nil, cliAuth{}, env, "h7=eu@h7:3399 ep ")
	get(cfg, []string{"h:3307"}, cliAuth{}, env, "h:3307=eu@h:3307 ep ")
	// 주소의 비밀번호는 그 주소의 사용자에게만 쓴다
	get(cfg, []string{"mysql://a:pa@h"}, cliAuth{}, env, "h=a@h:3399 pa ")
	get(cfg, []string{"mysql://a:pa@h"}, cliAuth{user: "b"}, nil, "h=b@h:3306 typed ")

	cnf := writeFile(t, "[mysqld]\nuser=no\n[mysql]\nuser=m\n[client]\nuser = cnfuser\npassword = \"c#n f\"  # comment\n!includedir /etc/x\n")
	get(cfg, []string{"h"}, cliAuth{defaultsFile: cnf}, nil, "h=cnfuser@h:3306 c#n f ")
	get(cfg, []string{"h"}, cliAuth{defaultsFile: cnf}, map[string]string{"MYSQL_PWD": "ep"}, "h=cnfuser@h:3306 ep ")
	get(cfg, []string{"h"}, cliAuth{defaultsFile: cnf, user: "z"}, nil, "h=z@h:3306 typed ") // 다른 사용자의 비밀번호는 쓰지 않는다
	asked := 0
	two, err := resolve([]string{"a", "b"}, nil, cfg, cliAuth{user: "u", askPassword: true, defaultsFile: cnf},
		passwords(map[string]string{"MYSQL_PWD": "x"}, &asked))
	if err != nil || len(two) != 2 || core.Deref(two[1].opts.Password) != "typed" || asked != 1 {
		t.Error("ask-pass", asked, err)
	}
}

func TestMyCnfValues(t *testing.T) {
	m := readMyCnf(writeFile(t, "\xef\xbb\xbf[client]\r\nuser=a\r\npassword=a#b\r\nssl-ca = '/x y' ; c\r\nskip-ssl\r\nempty =\r\n[other]\r\nuser=z\r\n"))
	if m["user"] != "a" || m["password"] != "a#b" || m["ssl_ca"] != "/x y" || m["empty"] != "" {
		t.Error(m)
	}
	if readMyCnf(filepath.Join(t.TempDir(), "none")) != nil {
		t.Error("missing file")
	}
}

func TestConfigErrors(t *testing.T) {
	for text, want := range map[string]string{
		"[server:a]\nserver = h\npassword = x\n":      "password",
		"[server:a]\nserver = h\npwd = x\n":           "password",
		"[server:a]\nserver = mysql://u:pw@h\n":       "password",
		"[server:a]\nserver = h\nprot = 1\n":          "prot",
		"[defaults]\nssl_mode = sometimes\n":          "ssl_mode",
		"[defaults]\ndatabase = x\n":                  "database",
		"[defaults]\nmode = Z\n":                      "mode",
		"[server:a]\nserver = mysql://h?ssl_mode=x\n": "ssl_mode",
	} {
		if _, err := loadConfig(writeFile(t, text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", text, err)
		}
	}
	if _, err := loadConfig("../../packaging/ini/mysqltop.ini.example"); err != nil {
		t.Error(err)
	}
}

func TestConnConfig(t *testing.T) {
	get := func(o ConnectOpts) *mysqldb.Config {
		t.Helper()
		c, err := connConfig(o)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c := get(ConnectOpts{}); c.Addr != "localhost:3306" || c.TLS == nil || !c.TLS.InsecureSkipVerify || !c.AllowFallbackToPlaintext || c.AllowCleartextPasswords {
		t.Errorf("PREFERRED: %+v", c)
	}
	if c := get(ConnectOpts{Host: "::1", Port: 3307, SSLMode: "DISABLED"}); c.Addr != "[::1]:3307" || c.TLS != nil || c.AllowCleartextPasswords {
		t.Errorf("DISABLED: %+v", c)
	}
	if c := get(ConnectOpts{Socket: "/tmp/s", SSLMode: "REQUIRED"}); c.Net != "unix" || c.Addr != "/tmp/s" || c.AllowFallbackToPlaintext || !c.AllowCleartextPasswords {
		t.Errorf("REQUIRED: %+v", c)
	}
	if c := get(ConnectOpts{Host: "h", SSLMode: "VERIFY_CA"}); c.TLS.VerifyConnection == nil || c.AllowFallbackToPlaintext {
		t.Errorf("VERIFY_CA: %+v", c)
	}
	if c := get(ConnectOpts{Host: "h", SSLMode: "VERIFY_IDENTITY"}); c.TLS.InsecureSkipVerify || c.TLS.ServerName != "h" {
		t.Errorf("VERIFY_IDENTITY: %+v", c)
	}
	for _, o := range []ConnectOpts{{SSLCA: "/no/such/ca"}, {SSLCA: writeFile(t, "junk")}, {SSLCert: "/no/such/cert"}} {
		if _, err := connConfig(o); err == nil {
			t.Errorf("%+v: expected an error", o)
		}
	}
}

func TestDecode(t *testing.T) {
	for _, c := range []struct {
		typ     string
		in, out any
	}{
		{"DECIMAL", []byte("1.50"), grid.Decimal(1.5)},
		{"DATETIME", []byte("2024-05-01 12:00:00.25"), time.Date(2024, 5, 1, 12, 0, 0, 25e7, time.UTC)},
		{"TIMESTAMP", []byte("0000-00-00 00:00:00"), "0000-00-00 00:00:00"},
		{"UNSIGNED BIGINT", []byte("18446744073709551615"), "18446744073709551615"},
		{"VARCHAR", []byte("한글"), "한글"}, {"BIGINT", int64(3), int64(3)}, {"DOUBLE", 2.5, 2.5}, {"TEXT", nil, nil},
	} {
		if got := decode(c.typ, c.in); got != c.out {
			t.Errorf("%s: %v (%T)", c.typ, got, got)
		}
	}
	if b, ok := decode("BLOB", []byte{0xff}).([]byte); !ok || b[0] != 0xff {
		t.Error("blob")
	}
}

func TestErrors(t *testing.T) {
	denied := fmt.Errorf("x: %w", &mysqldb.MySQLError{Number: 1142, Message: "denied\n here"})
	if s := shortErr(denied); s != "denied here (1142)" || connectionLost(denied) {
		t.Error(s)
	}
	for _, e := range []error{errors.New("EOF"), mysqldb.ErrInvalidConn, &mysqldb.MySQLError{Number: 1053}, &mysqldb.MySQLError{Number: 1927}} {
		if !connectionLost(e) {
			t.Error("must reconnect:", e)
		}
	}
	if s := shortErr(context.DeadlineExceeded); s != "timeout expired" {
		t.Error(s)
	}
	for msg, want := range map[string]string{
		"cannot connect: Access denied for user 'x'@'h' (1045)":     "access denied",
		"cannot connect: Host 'h' is not allowed to connect (1130)": "CREATE USER",
		"cannot connect: " + shortErr(mysqldb.ErrNoTLS):             "--ssl-mode",
		"cannot connect: " + shortErr(mysqldb.ErrCleartextPassword): "use ssl_mode",
		"cannot connect: timeout expired":                           "bind_address",
		"variables query failed: you need the PROCESS (1227)":       "REPLICATION CLIENT",
		"cannot connect: Too many connections (1040)":               "cannot query db1",
	} {
		if got := friendlyError("db1", errors.New(msg)); !strings.Contains(got, want) {
			t.Errorf("%s → %s", msg, got)
		}
	}
}

// --- 모델 ---

func doc(kv ...any) *grid.Doc { return grid.NewDoc().With(kv...) }

var testNow = time.Date(2024, 1, 1, 12, 0, 30, 0, time.UTC)

func testStatus(ts float64, questions int, kv ...any) *sample {
	st := doc("Uptime", fmt.Sprint(int(ts)), "Questions", fmt.Sprint(questions), "Com_select", fmt.Sprint(questions/2), "Threads_connected", "12",
		"Innodb_buffer_pool_read_requests", fmt.Sprint(questions*10), "Innodb_buffer_pool_reads", fmt.Sprint(questions/10),
		"Innodb_row_lock_waits", fmt.Sprint(questions/100), "Innodb_row_lock_time", fmt.Sprint(questions)).With(kv...)
	return &sample{repl: &ReplStatus{}, doc: doc("host", "db1", "port", int64(3306), "version", "8.0.36", "version_comment", "MySQL Community Server - GPL",
		"ts", ts, "now", testNow, "status", st, "vars", doc("max_connections", "151"), "metrics", doc("trx_rseg_history_len", 42.0))}
}

func TestGaugesAndRates(t *testing.T) {
	a, b := testStatus(1000, 1000), testStatus(1002, 3000)
	g := newGauges(b)
	if g.version != "MySQL 8.0.36" || g.edition != "Community" || math.Abs(g.connPct()-7.947) > 0.001 || *g.historyLen != 42 || g.role != "standalone" {
		t.Errorf("%+v", g)
	}
	r := newRates(b, a)
	if r == nil || r.dt != 2 || r.per("questions") != 1000 || r.per("select") != 500 || r.hitRatio() != 99 || r.rowLockWaitMs() != 100 {
		t.Errorf("%+v", r)
	}
	if newRates(a, b) != nil || newRates(a, a) != nil || newRates(a, nil) != nil || newRates(testStatus(2000, 1, "Uptime", "3"), b) != nil {
		t.Error("rates over a restart")
	}
	for _, c := range [][3]string{{"8.4.0", "MySQL Community Server - GPL", "MySQL 8.4.0"}, {"11.4.2-MariaDB-ubu2404", "x", "MariaDB 11.4.2"},
		{"8.0.35-27", "Percona Server (GPL), Release 27", "Percona 8.0.35-27"}, {"5.7.44-log", "", "MySQL 5.7.44"}} {
		if got := productName(c[0], c[1]); got != c[2] {
			t.Error(got)
		}
	}
}

func sess(id int64, cmd string, secs int64, kv ...any) Session {
	return newSession(doc("ID", id, "USER", "app", "HOST", fmt.Sprintf("10.0.0.%d:5%d", id, id), "DB", "shop", "COMMAND", cmd, "TIME", secs,
		"STATE", "", "INFO", fmt.Sprintf("SELECT  %d\n FROM t", id)).With(kv...))
}

func TestSessions(t *testing.T) {
	if s := sess(5, "Query", 1); s.ID != 5 || !s.active() || s.Info != "SELECT 5 FROM t" || s.isBackground() {
		t.Errorf("%+v", s)
	}
	for _, s := range []Session{sess(6, "Sleep", 1), sess(7, "Query", 1, "USER", "event_scheduler"), sess(8, "Binlog Dump GTID", 1)} {
		if !s.isBackground() {
			t.Errorf("%+v", s)
		}
	}
	if s := newSession(doc("Id", int64(1), "Time", int64(1), "Time_ms", grid.Decimal(1534.5))); s.Secs != 1.5345 {
		t.Error(s.Secs)
	}
	for in, want := range map[string]string{"10.0.0.5:51234": "10.0.0.5", "localhost": "localhost", "[::1]:3306": "[::1]", "fe80::1": "fe80::1"} {
		if got := clientHost(in); got != want {
			t.Error(got)
		}
	}
}

func chains(ss []Session) string {
	var out []string
	for _, b := range blockingChains(ss) {
		out = append(out, fmt.Sprintf("%d/%d/%d", ss[b.Index].ID, b.Depth, b.Blocking))
	}
	return strings.Join(out, " ")
}

func TestAttachWaitsPrefersLockHolder(t *testing.T) {
	age := 30.0
	ss := []Session{sess(10, "Sleep", 30), sess(11, "Query", 50), sess(12, "Query", 4)}
	ss[0].TrxSecs = &age
	attachWaits(ss, []LockWait{
		{Waiting: 11, Blocking: 10, Kind: "row", Mode: "X", Object: "shop.t (PRIMARY)"},
		{Waiting: 12, Blocking: 11, Kind: "row", BlockerWaiting: true}, // InnoDB는 먼저 기다리는 11도 12를 막는다고 보고한다
		{Waiting: 12, Blocking: 10, Kind: "row"},
	})
	if ss[1].BlockedBy != 10 || ss[2].BlockedBy != 10 || !slices.Equal(ss[2].Blockers, []int64{10, 11}) {
		t.Errorf("%+v", ss)
	}
	if got := chains(ss); got != "10/0/2 11/1/0 12/1/0" {
		t.Error(got)
	}
	cycle := []Session{sess(1, "Query", 1), sess(2, "Query", 1)}
	cycle[0].BlockedBy, cycle[1].BlockedBy = 2, 1
	if n := len(blockingChains(cycle)); n != 2 {
		t.Error(n)
	}
}

func TestMDLWaits(t *testing.T) {
	m := func(id int64, typ, status string, secs int64) *grid.Doc {
		return doc("object_schema", "shop", "object_name", "t", "lock_type", typ, "lock_status", status, "processlist_id", id, "wait_secs", secs)
	}
	// 30: 오래 열린 트랜잭션(SR 보유) ← 31: ALTER (X 대기) ← 32, 33: SELECT (SR 대기)
	waits := mdlWaits([]*grid.Doc{m(30, "SHARED_READ", "GRANTED", 60), m(31, "SHARED_UPGRADABLE", "GRANTED", 20), m(31, "EXCLUSIVE", "PENDING", 20),
		m(32, "SHARED_READ", "PENDING", 5), m(33, "SHARED_READ", "PENDING", 3)})
	var pairs []string
	for _, w := range waits {
		pairs = append(pairs, fmt.Sprintf("%d<%d", w.Waiting, w.Blocking))
	}
	if got := strings.Join(pairs, " "); got != "31<30 32<31 33<31" {
		t.Error(got)
	}
	ss := []Session{sess(30, "Sleep", 60), sess(31, "Query", 20), sess(32, "Query", 5), sess(33, "Query", 3)}
	attachWaits(ss, waits)
	if got := chains(ss); !strings.HasPrefix(got, "30/0/") || !strings.Contains(got, " 31/1/") || !strings.HasSuffix(got, " 32/2/0 33/2/0") ||
		ss[1].LockKind != "MDL" || ss[1].LockMode != "EXCLUSIVE" {
		t.Error(got)
	}
	// 읽기 잠금(SRO)은 SELECT를 막지 않지만 쓰기 잠금(SNRW)은 막는다. 배타 잠금(X)은 모두 막는다
	for other, ok := range map[string]bool{"SHARED_READ_ONLY": true, "SHARED_NO_WRITE": true, "SHARED_NO_READ_WRITE": false, "EXCLUSIVE": false} {
		if mdlCompatible(mdlGranted, "SHARED_READ", other) != ok {
			t.Error("granted", other)
		}
	}
	if !mdlCompatible(mdlGranted, "INTENTION_EXCLUSIVE", "EXCLUSIVE") || mdlCompatible(mdlPending, "SHARED_WRITE", "SHARED_NO_WRITE") {
		t.Error("matrix")
	}
}

func TestDeadlocks(t *testing.T) {
	read := func(f string) string {
		b, err := os.ReadFile("testdata/" + f)
		if err != nil {
			t.Fatal(err)
		}
		return strings.ReplaceAll(string(b), "\r\n", "\n")
	}
	d := parseDeadlock(read("deadlock_80.txt"))
	if d.Err != "" || d.When != "2026-11-26 06:26:20" || len(d.Txns) != 2 || d.Victim != 2 {
		t.Fatalf("%+v", d)
	}
	x := d.Txns[0]
	if x.Thread != 53 || x.TrxID != "12531" || x.User != "root" || x.Host != "172.17.0.1" || !strings.Contains(x.Query, "UPDATE pair") ||
		!strings.Contains(x.Holds, "mysqltop_demo.pair") || !strings.Contains(x.Waits, "PRIMARY") || x.RowsLocked != "2" || x.Undo != "1" {
		t.Errorf("%+v", x)
	}
	m := parseDeadlock(read("deadlock_mariadb.txt"))
	if len(m.Txns) != 2 || m.Victim != 1 {
		t.Fatalf("%+v", m)
	}
	x = m.Txns[0] // 보유 락은 CONFLICTING WITH의 trx id로 찾는다
	if x.Thread != 31 || x.User != "root" || x.Query != "UPDATE pair SET v = v + 1 WHERE id = 1" || !strings.Contains(x.Holds, "pair") ||
		!strings.Contains(x.Waits, "pair") {
		t.Errorf("%+v", x)
	}
	if parseDeadlock("no sections here").Err == "" {
		t.Error("no deadlock")
	}
	for rest, want := range map[string]string{"localhost 127.0.0.1 root updating": "localhost root", "10.0.0.1 app": "10.0.0.1 app",
		"localhost root": "localhost root", "": " "} {
		x := parseDeadlockTxn(1, "MySQL thread id 5, OS thread handle 0x1, query id 9 "+rest+"\nSELECT 1")
		if got := x.Host + " " + x.User; got != want || x.Query != "SELECT 1" {
			t.Errorf("%q: %q %q", rest, got, x.Query)
		}
	}
}

// --- 화면 ---

func press(a *core.App, ks ...string) (act core.Action) {
	for _, k := range ks {
		act = a.HandleKey(k)
	}
	return act
}

func screen(a *core.App) string {
	buf := core.NewBuffer(160, 30)
	core.Draw(a, buf, &core.UIState{})
	return buf.Text()
}

func TestKillKeys(t *testing.T) {
	a := core.NewApp(Spec, []string{"a"}, Queries, 1, false)
	a.Cur().Apply(&Snapshot{mode: Queries, status: testStatus(1000, 1), hasSessions: true,
		sessions: []Session{sess(51, "Query", 1), sess(52, "Query", 50), sess(53, "Sleep", 3)}})
	if tb := a.Table(); len(tb.Rows) != 2 || tb.Rows[0].Cells[0].Text != "52" || !strings.Contains(tb.Title, "1 sleeping/background hidden") {
		t.Error(tb.TSV(true))
	}
	none := fmt.Sprintf("%+v", core.Action{})
	for key, want := range map[string]string{"k": "KILL connection 52? (y/N)", "x": "KILL QUERY 52 (stop the running statement only)? (y/N)"} {
		press(a, key)
		if s := screen(a); !strings.Contains(s, want) {
			t.Error(s)
		}
		if act := press(a, "n"); a.Message() != Spec.KillCancelled || fmt.Sprintf("%+v", act) != none {
			t.Error(a.Message())
		}
		if act := press(a, key, "y"); fmt.Sprintf("%+v", act) == none {
			t.Error("kill was not requested")
		}
	}
	press(a, "T")
	a.Cur().Apply(&Snapshot{mode: Transactions, status: testStatus(1001, 1), hasTxns: true, txns: []Txn{newTxn(doc("trx_id", "77",
		"trx_mysql_thread_id", int64(70), "trx_state", "RUNNING", "trx_started", testNow.Add(-40*time.Second), "command", "Sleep", "time", int64(39),
		"now", testNow))}})
	if r := a.Table().Rows[0]; r.Cells[2].Text != "IDLE" || r.Tone != grid.Bad || r.Cells[4].Num != 39 {
		t.Error(a.Table().TSV(true))
	}
	press(a, "k")
	if !strings.Contains(screen(a), "KILL connection 70 and roll back its transaction? (y/N)") {
		t.Error(screen(a))
	}
}

func TestModeErrorStaysWithItsMode(t *testing.T) {
	a := core.NewApp(Spec, []string{"a"}, Waits, 1, false)
	a.Cur().Apply(&Snapshot{mode: Waits, status: testStatus(1000, 1), err: "wait events query failed: denied (1142)"})
	if s := a.Table().Title; s != "not available: wait events query failed: denied (1142)" {
		t.Error(s)
	}
	a.Mode = Commands
	if s := a.Table().Title; strings.Contains(s, "not available") {
		t.Error(s)
	}
}

func TestCheckpointAgeTone(t *testing.T) {
	s := newServer("a").(*server)
	st := testStatus(1000, 1)
	st.doc.Doc("vars").Set("innodb_redo_log_capacity", "1000")
	for lsn, want := range map[int]grid.Tone{1500: grid.Normal, 1600: grid.Warn, 1800: grid.Bad} {
		s.Apply(&Snapshot{mode: Buffers, status: st, innodb: map[string]string{"LOG": fmt.Sprintf("Log sequence number %d\nLast checkpoint at 1000", lsn)}})
		rows := buffersTable(s).Rows
		i := slices.IndexFunc(rows, func(r grid.Row) bool { return r.Cells[0].Text == "checkpoint age" })
		if i < 0 || rows[i].Tone != want {
			t.Error(lsn, i)
		}
	}
}

func TestEveryModeWithoutData(t *testing.T) {
	a := core.NewApp(Spec, []string{"a"}, Queries, 1, false)
	check := func() {
		for _, m := range Spec.Modes {
			a.Mode = m.Key
			tb := a.Table()
			for _, r := range tb.Rows {
				if len(r.Cells) != len(tb.Columns) {
					t.Errorf("%s: row width", m.Title)
				}
			}
			header(a.Cur())
			screen(a)
		}
	}
	check()
	a.Cur().Apply(&Snapshot{mode: Status, status: &sample{doc: grid.NewDoc()}}) // 빈 상태
	check()
	for ts := range 2 {
		a.Cur().Apply(&Snapshot{mode: Status, status: testStatus(1000+float64(ts), ts), deadlock: &Deadlock{Err: "none"}, hasSchemas: true, hasWaits: true,
			hasDigests: true, hasFiles: true, hasSessions: true, hasTxns: true})
		check()
	}
}
