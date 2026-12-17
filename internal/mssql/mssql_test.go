package mssql

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"

	mssqldb "github.com/microsoft/go-mssqldb"
)

func passwords(env map[string]string, typed string) *core.PasswordSource {
	return &core.PasswordSource{Service: AppName, Getenv: func(k string) string { return env[k] },
		Prompt: func(string) (string, error) { return typed, nil }, DefaultUser: func() string { return "" }}
}

func TestParseAddress(t *testing.T) {
	for spec, want := range map[string][3]string{ // server, user, database
		"db1":                           {"db1"},
		"db1:1433":                      {"db1,1433"},
		"db1,1433":                      {"db1,1433"},
		`sa@db1\SQL2022`:                {`db1\SQL2022`, "sa"},
		`DOM\user@db1`:                  {"db1", `DOM\user`},
		"[::1]:1444":                    {"::1,1444"},
		"[::1]":                         {"::1"},
		"tcp:db1,1433":                  {"tcp:db1,1433"},
		`sqlserver://db1\INST`:          {`db1\INST`},
		"mssql://u@db1:1500/my%20db":    {"db1,1500", "u", "my db"},
		"MSSQL://db1?initial catalog=x": {"db1", "", "x"},
	} {
		a, err := parseAddress(spec)
		if got := [3]string{a.server, a.user, a.database}; err != nil || got != want {
			t.Errorf("%q: got %q want %q (%v)", spec, got, want, err)
		}
	}
	a, err := parseAddress("mssql://mon:p%40ss@db1:1500/shop?Encrypt=no&TrustServerCertificate=yes&MultiSubnetFailover=Yes&driver=x")
	if err != nil || *a.password != "p@ss" || a.encrypt != "no" || !*a.trustCert || a.options != "MultiSubnetFailover=Yes" {
		t.Errorf("%+v %v", a, err)
	}
	for _, spec := range []string{"", "u@", "mssql://u:pw@/db", "mssql://h?encrypt=maybe", "mssql://h?trust_cert=2x"} {
		if _, err := parseAddress(spec); err == nil || strings.Contains(err.Error(), "pw") {
			t.Errorf("%q: %v", spec, err)
		}
	}
	if s := maskAddress("mssql://u:secret@h?a=1&PWD=secret"); s != "mssql://u:***@h?a=1&PWD=***" {
		t.Error(s)
	}
}

const testINI = `
[defaults]
interval = 3
mode = w
user = monitor
trust_cert = yes
default = prod
driver = ODBC Driver 18 for SQL Server

[server:prod-a]
server = db1,1433
groups = prod
password_env = PROD_PW

[server:prod-b]
server = db2\INST
groups = prod, analytics
user = other
encrypt = strict

[server:local]
server = localhost
user =
options = ApplicationIntent=ReadOnly
`

func writeConfig(t *testing.T, text string) string {
	p := filepath.Join(t.TempDir(), "m.ini")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConfigResolve(t *testing.T) {
	cfg, err := loadConfig(writeConfig(t, testINI))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Mode != Waits || cfg.Interval != 3 || !strings.Contains(describe(cfg), "prod-a") {
		t.Errorf("%+v", cfg)
	}
	get := func(names, groups []string, cli cliAuth, env map[string]string, want ...string) []target {
		t.Helper()
		ts, err := resolve(names, groups, cfg, cli, passwords(env, "typed"))
		var labels []string
		for _, x := range ts {
			labels = append(labels, x.label)
		}
		if err != nil || !slices.Equal(labels, want) {
			t.Fatalf("%v: %v %v", names, labels, err)
		}
		return ts
	}
	check := func(x target, want string) {
		t.Helper()
		pw := "-"
		if x.opts.Password != nil {
			pw = *x.opts.Password
		}
		o := x.opts
		if got := strings.Join([]string{o.Server, o.User, pw, o.Encrypt, o.Options}, "|"); got != want {
			t.Errorf("got %s want %s", got, want)
		}
	}
	ts := get(nil, nil, cliAuth{}, map[string]string{"PROD_PW": "pa", "MSSQL_PASSWORD": "fallback"}, "prod-a", "prod-b")
	check(ts[0], "db1,1433|monitor|pa||")
	check(ts[1], `db2\INST|other|fallback|strict|`)
	if !*ts[0].opts.TrustCert {
		t.Error("trust_cert")
	}
	one := func(name string, cli cliAuth, env map[string]string) target {
		return get([]string{name}, nil, cli, env, name)[0]
	}
	check(one("prod-b", cliAuth{}, map[string]string{"MSSQLTOP_PASSWORD_PROD_B": "named"}), `db2\INST|other|named|strict|`)
	check(one("prod-b", cliAuth{}, nil), `db2\INST|other|typed|strict|`)
	check(one("db9,1500", cliAuth{windowsAuth: true}, nil), "db9,1500||-||")
	check(one("local", cliAuth{}, nil), "localhost||-||ApplicationIntent=ReadOnly") // user = (빈 값) → Windows 인증
	p := "p"
	x := one("prod-a", cliAuth{user: "u", password: &p, expand: true, encrypt: "no"}, nil)
	check(x, "db1,1433|u|p|no|")
	if !x.expand {
		t.Error("expand")
	}
	get([]string{"@prod", "prod-a"}, []string{"analytics"}, cliAuth{}, nil, "prod-a", "prod-b")
	if _, err := resolve([]string{"@nope"}, nil, cfg, cliAuth{}, passwords(nil, "")); err == nil {
		t.Error("unknown group")
	}

	cfg = &config{}
	check(get(nil, nil, cliAuth{}, map[string]string{"MSSQL_SERVER": "db7:1500"}, "db7,1500")[0], "db7,1500||-||")
	check(get(nil, nil, cliAuth{}, nil, "localhost")[0], "localhost||-||")
	// 주소의 비밀번호는 그 주소의 사용자에게만 쓴다
	check(get([]string{"mssql://a:pa@h"}, nil, cliAuth{}, nil, "h")[0], "h|a|pa||")
	check(get([]string{"mssql://a:pa@h"}, nil, cliAuth{user: "b"}, nil, "h")[0], "h|b|typed||")
}

func TestConfigErrors(t *testing.T) {
	for _, text := range []string{
		"[server:x]\nserver = h\npassword = no\n", "[server:x]\nserver = h\npwd = no\n", "[server:x]\nserver = h\noptions = PWD=x\n",
		"[server:x]\nserver = h\noptions = a=b; pwd =x\n", "[server:x]\nserver = mssql://u:pw@h\n", "[server:x]\nserver = mssql://h?pwd=x\n",
		"[server:x]\nsrv = h\n", "[server:x]\n", "[defaults]\nmode = Z\n", "[defaults]\nencrypt = maybe\n", "[defaults]\ndatabase = x\n", "[weird]\n",
	} {
		if _, err := loadConfig(writeConfig(t, text)); err == nil {
			t.Errorf("%q: expected an error", text)
		}
	}
	if _, err := loadConfig(filepath.Join(t.TempDir(), "nope.ini")); err == nil {
		t.Error("missing file")
	}
}

func TestExampleConfig(t *testing.T) {
	files, _ := filepath.Glob("../../packaging/ini/mssqltop*")
	for _, f := range files {
		if _, err := loadConfig(f); err != nil {
			t.Error(f, err)
		}
	}
	if len(files) == 0 {
		t.Error("no example config")
	}
}

func TestSplitOptions(t *testing.T) {
	got, err := splitOptions(" ;APP = x ; PWD={p;w}}d};;Encrypt=no;Empty=")
	want := [][2]string{{"app", "x"}, {"pwd", "p;w}d"}, {"encrypt", "no"}, {"empty", ""}}
	if err != nil || !slices.Equal(got, want) {
		t.Error(got, err)
	}
	for _, s := range []string{"foo", "a=b;foo;c=d", "a={x", "a={x}}"} {
		if _, err := splitOptions(s); err == nil {
			t.Errorf("%q: expected an error", s)
		}
	}
}

func TestConnConfig(t *testing.T) {
	pw := `p;w}d"=`
	yes := true
	get := func(o ConnectOpts) string {
		t.Helper()
		c, err := connConfig(o)
		if err != nil {
			t.Fatal(err)
		}
		insecure := c.TLSConfig != nil && c.TLSConfig.InsecureSkipVerify
		return fmt.Sprintf("%s|%s|%d|%s|%s|%s|enc=%d|insecure=%v|ro=%v", c.Host, c.Instance, c.Port, c.Database, c.User, c.AppName, c.Encryption, insecure, c.ReadOnlyIntent)
	}
	for want, o := range map[string]ConnectOpts{
		"db1|inst|0|master|mon|mssqltop|enc=1|insecure=true|ro=false": {Server: `db1\inst`, User: "mon", Password: &pw, TrustCert: &yes},
		"db1||1500|shop|mon|mssqltop|enc=1|insecure=false|ro=true":    {Server: "db1,1500", User: "mon", Database: "shop", Options: "ApplicationIntent=ReadOnly;"},
		"db1||0|o|u|x|enc=0|insecure=true|ro=false":                   {Server: "db1", User: "mon", Database: "shop", Encrypt: "no", Options: "app=x;database=o;uid=u;language=us"},
		"db1||0|master|mon|mssqltop|enc=4|insecure=false|ro=false":    {Server: "db1", User: "mon", Encrypt: "strict"},
	} {
		if got := get(o); got != want {
			t.Errorf("%+v:\n got  %s\n want %s", o, got, want)
		}
	}
	c, err := connConfig(ConnectOpts{Server: "db1", User: "u", Password: &pw})
	if err != nil || c.Password != pw || !slices.Equal(c.Protocols, []string{"tcp"}) {
		t.Error(c.Protocols, err)
	}
	for _, s := range []string{"Authentication=ActiveDirectoryPassword", "foo=1", "encrypt=perhaps", "oops"} {
		if _, err := connConfig(ConnectOpts{Server: "db1", User: "u", Options: s}); err == nil {
			t.Errorf("%q: expected an error", s)
		}
	}
}

func TestErrors(t *testing.T) {
	perm := mssqldb.Error{Number: 300, Class: 14, Message: "VIEW SERVER STATE permission\r\n was denied."}
	if s := shortErr(fmt.Errorf("x: %w", perm)); s != "VIEW SERVER STATE permission was denied. (300)" || errorNumber(perm) != 300 {
		t.Error(s)
	}
	if connectionLost(perm) || !connectionLost(mssqldb.Error{Class: 20}) || !connectionLost(errors.New("EOF")) {
		t.Error("connectionLost")
	}
	if s := shortErr(context.DeadlineExceeded); s != "timeout expired" {
		t.Error(s)
	}
	for msg, want := range map[string]string{
		"cannot connect: Login failed for user 'x'. (18456)":           "login failed",
		"cannot connect: 사용자 'x'이(가) 로그인하지 못했습니다. (18456)":             "login failed",
		"cannot connect: tls: failed to verify certificate":            "--trust-cert",
		"status query failed: VIEW SERVER STATE permission was denied": "VIEW SERVER STATE (",
		"status query failed: 사용 권한이 거부되었습니다. (300)":                   "VIEW SERVER STATE (",
		"cannot connect: timeout expired":                              "firewall",
		"cannot connect: option foo is not supported":                  "db1: cannot connect: option foo is not supported",
		"something else": "cannot query db1",
	} {
		if got := friendlyError("db1", errors.New(msg)); !strings.Contains(got, want) {
			t.Errorf("%s → %s", msg, got)
		}
	}
}

func doc(kv ...any) *grid.Doc {
	d := grid.NewDoc()
	for i := 0; i < len(kv); i += 2 {
		d.Set(kv[i].(string), kv[i+1])
	}
	return d
}

var testStart = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

func testStatus(ticks, batch int64, waits ...any) *grid.Doc {
	s := parseStatus([][]*grid.Doc{
		{doc("host", "SQL1", "version", "16.0.1220.3", "edition", "Developer Edition (64-bit)", "start_time", testStart,
			"now", testStart.Add(time.Duration(ticks)*time.Millisecond), "ms_ticks", ticks, "cpu_count", int64(8))},
		{doc("o", "MSSQL$X:SQL Statistics", "c", "Batch Requests/sec", "v", batch), doc("o", "SQLServer:Buffer Manager", "c", "Page life expectancy", "v", int64(300))},
		{doc("user", int64(5))}, {doc("reads", ticks/100, "stall_read_ms", ticks/10)}, {}, {doc("sql", int64(30), "idle", int64(60))}, {},
	})
	w := s.Doc("waits")
	for i := 0; i < len(waits); i += 2 {
		w.Set(waits[i].(string), waits[i+1])
	}
	return s
}

func TestGaugesAndRates(t *testing.T) {
	a := testStatus(1000, 100, "LCK_M_X", waitStat{1, 100, 1}, "SLEEP_TASK", waitStat{9, 9999, 0})
	b := testStatus(3000, 300, "LCK_M_X", waitStat{3, 500, 5}, "SLEEP_TASK", waitStat{99, 99999, 0}, "WRITELOG", waitStat{10, 40, 0})
	g := newGauges(b)
	if g.uptime != 3 || g.ple != 300 || g.cpuText() != "sql 30% other 10%" || g.version != "2022 (16.0.1220)" || g.role != "standalone" || g.edition != "Developer" {
		t.Errorf("%+v", g)
	}
	r := newRates(b, a)
	if r.dt != 2 || r.per("batch") != 100 || r.readLatency() != 10 || r.waitMs != 220 || r.topWait != "LCK_M_X" {
		t.Errorf("%+v", r)
	}
	b.Set("start_time", testStart.Add(time.Hour)) // 재시작
	if newRates(b, a) != nil || newRates(a, a) != nil || newRates(a, nil) != nil {
		t.Error("rates over a restart")
	}
	for name, want := range map[string]string{"LCK_M_S": "Lock", "PAGEIOLATCH_EX": "Buffer IO", "CXPACKET": "Parallelism", "WRITELOG": "Tran Log IO", "X": "Other"} {
		if got := waitCategory(name); got != want {
			t.Error(name, got)
		}
	}
	if versionName("99.1.2.3") != "99.1.2" || !isBenignWait("SLEEP_FOO") || isBenignWait("PAGEIOLATCH_SH") {
		t.Error("version / benign")
	}
}

func testSession(spid, blockedBy int64, kv ...any) Session {
	return newSession(doc(append([]any{"session_id", spid, "request_id", int64(0), "elapsed_ms", spid * 10, "is_user_process", true,
		"blocking_session_id", blockedBy, "statement", fmt.Sprintf("SELECT  %d", spid)}, kv...)...))
}

func TestBlockingCycleTerminates(t *testing.T) {
	if n := len(blockingChains([]Session{testSession(1, 2), testSession(2, 1)})); n != 2 {
		t.Error(n)
	}
}

func press(a *core.App, ks ...string) (act core.Action) {
	for _, k := range ks {
		act = a.HandleKey(k)
	}
	return act
}

func TestKillKey(t *testing.T) {
	a := core.NewApp(Spec, []string{"a"}, Queries, 1, false)
	a.Cur().Apply(&Snapshot{mode: Queries, status: testStatus(1000, 1), hasSession: true,
		sessions: []Session{testSession(51, 0), testSession(52, 0), testSession(9, 0, "is_user_process", false)}})
	tb := a.Table()
	if len(tb.Rows) != 2 || tb.Rows[0].Cells[0].Text != "52" || !strings.Contains(tb.Title, "1 background/idle hidden") {
		t.Error(tb.Title, len(tb.Rows))
	}
	press(a, "k")
	buf := core.NewBuffer(120, 20)
	core.Draw(a, buf, &core.UIState{})
	if !strings.Contains(buf.Text(), "52") {
		t.Error(buf.Text())
	}
	press(a, "n")
	if a.Message() != Spec.KillCancelled {
		t.Error(a.Message())
	}
	if act := press(a, "k", "y"); fmt.Sprintf("%+v", act) == fmt.Sprintf("%+v", core.Action{}) {
		t.Error("kill was not requested")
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
		}
	}
	check()
	for _, ticks := range []int64{1000, 2000} {
		a.Cur().Apply(&Snapshot{mode: Status, status: testStatus(ticks, ticks), repl: &ReplStatus{Err: "nope"}, hasDBs: true, dbs: []DBInfo{{Name: "x"}}})
		check()
	}
	a.Cur().Apply(&Snapshot{mode: Status, status: grid.NewDoc()}) // 빈 상태
	check()
}
