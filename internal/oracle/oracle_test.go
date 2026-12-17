package oracle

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

	go_ora "github.com/sijms/go-ora/v2"
	"github.com/sijms/go-ora/v2/configurations"
	"github.com/sijms/go-ora/v2/network"
)

func passwords(env map[string]string, typed string) *core.PasswordSource {
	return &core.PasswordSource{Service: AppName, Getenv: func(k string) string { return env[k] },
		Prompt: func(string) (string, error) { return typed, nil }, DefaultUser: func() string { return "" }}
}

func TestParseAddress(t *testing.T) {
	for spec, want := range map[string]string{ // host|port|service|sid|user|role
		"db1/ORCL":                               "db1|1521|ORCL|||",
		"db1:1600/orcl.example.com":              "db1|1600|orcl.example.com|||",
		"//db1:1600/orcl":                        "db1|1600|orcl|||",
		"c##mon@db1/ORCL":                        "db1|1521|ORCL||c##mon|",
		"db1:1521:ORCL":                          "db1|1521||ORCL||",
		"db1":                                    "db1|1521||||",
		"[::1]:1600/x":                           "::1|1600|x|||",
		"oracle://u@db1/x?SID=S":                 "db1|1521|x|S|u|",
		"ORACLE://c%23%23m@db1:1/x?role=SYSDBA":  "db1|1|x||c##m|sysdba",
		"oracle://db1?service_name=x&role=sysdg": "db1|1521|x|||sysdg",
	} {
		a, err := parseAddress(spec)
		if got := fmt.Sprintf("%s|%d|%s|%s|%s|%s", a.host, a.port, a.service, a.sid, a.user, a.role); err != nil || got != want {
			t.Errorf("%q: got %s want %s (%v)", spec, got, want, err)
		}
	}
	a, err := parseAddress("oracle://mon:p%40s/s@db1:1600/shop?SSL=enable&ssl_verify=false&Wallet+Password=w")
	if err != nil || *a.password != "p@s/s" || fmt.Sprint(a.options) != "[[SSL enable] [SSL VERIFY false] [WALLET PASSWORD w]]" || a.label() != "db1:1600/shop" {
		t.Errorf("%+v %v", a, err)
	}
	for _, spec := range []string{"", "u@", "/x", "db1:abc/x", "db1:99999/x", "db1::S", "a b/x", "oracle://u:pw@/x", "oracle://h/x?role=king",
		"oracle://h/x?trace_file=/tmp/x", "scott/pw@db1/x", "oracle://h:1:2:3/x"} {
		if _, err := parseAddress(spec); err == nil || strings.Contains(err.Error(), "pw") {
			t.Errorf("%q: %v", spec, err)
		}
	}
	for in, want := range map[string]string{
		"oracle://u:se/c@ret@h/x?wallet_password=secret&SSL=enable": "oracle://u:***@h/x?wallet_password=***&SSL=enable",
		"oracle://u@h/x?a=1&wallet%20password=secret":               "oracle://u@h/x?a=1&wallet%20password=***",
		"u@h/x": "u@h/x",
	} {
		if s := maskAddress(in); s != want {
			t.Error(s)
		}
	}
}

// TestURL은 드라이버가 우리가 만든 접속 문자열을 같은 뜻으로 읽는지 본다.
func TestURL(t *testing.T) {
	pw := `p@s/s:w?o&r#d %41+"`
	parse := func(o ConnectOpts) *configurations.ConnectionConfig {
		t.Helper()
		c, err := go_ora.ParseConfig(o.url())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	c := parse(ConnectOpts{Host: "::1", Port: 1600, Service: "my svc", User: `c##"m@n`, Password: &pw, Role: "sysdg", Instance: "rac2",
		Options: [][2]string{{"SSL", "enable"}, {"SSL VERIFY", "false"}, {"ENCRYPTION", "required"}}})
	if c.UserID != `c##"m@n` || c.Password != pw || c.ServiceName != "my svc" || c.Servers[0].Addr != "::1" || c.Servers[0].Port != 1600 ||
		c.DBAPrivilege != configurations.SYSDG || c.InstanceName != "rac2" || c.Protocol != "tcps" || c.SSLVerify || c.EncServiceLevel != 3 ||
		c.ProgramName != AppName || c.Timeout != queryTimeout+5*time.Second || c.ConnectTimeout != loginTimeout {
		t.Errorf("%+v", c)
	}
	if c = parse(ConnectOpts{Host: "h", Port: 1, SID: "X", User: "u", Password: &pw}); c.SID != "X" || c.ServiceName != "" || c.DBAPrivilege != configurations.NONE {
		t.Errorf("%+v", c)
	}
}

const testINI = `
[defaults]
interval = 3
mode = w
user = c##monitor
default = prod
service = ORCLCDB

[server:prod-a]
server = db1:1600/salescdb
groups = prod
password_env = PROD_PW
expand = yes

[server:prod-b]
server = db2
groups = prod, analytics
user = other
options = SSL=enable&SSL_VERIFY=false
role = sysdg

[server:wallet]
server = db3/x
options = SSL=enable;WALLET=/w
`

func writeConfig(t *testing.T, text string) string {
	p := filepath.Join(t.TempDir(), "o.ini")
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
	if list := describe(cfg); cfg.Mode != Waits || cfg.Interval != 3 || !strings.Contains(list, "prod-a") || !strings.Contains(list, "instances") {
		t.Errorf("%+v %s", cfg, list)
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
		o, pw := x.opts, "-"
		if o.Password != nil {
			pw = *o.Password
		}
		if got := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%v", o.addr(), o.Service, o.SID, o.User, pw, o.Role, o.Options); got != want {
			t.Errorf("got %s want %s", got, want)
		}
	}
	ts := get(nil, nil, cliAuth{}, map[string]string{"PROD_PW": "pa", "ORACLE_PASSWORD": "fallback"}, "prod-a", "prod-b")
	check(ts[0], "db1:1600|salescdb||c##monitor|pa||[]")
	check(ts[1], "db2:1521|ORCLCDB||other|fallback|sysdg|[[SSL enable] [SSL VERIFY false]]")
	if !ts[0].expand || ts[1].expand {
		t.Error("expand")
	}
	one := func(name string, cli cliAuth, env map[string]string, label string) target {
		t.Helper()
		return get([]string{name}, nil, cli, env, label)[0]
	}
	check(one("prod-b", cliAuth{}, map[string]string{"ORACLETOP_PASSWORD_PROD_B": "named", "ORACLE_PASSWORD": "x"}, "prod-b"),
		"db2:1521|ORCLCDB||other|named|sysdg|[[SSL enable] [SSL VERIFY false]]")
	check(one("wallet", cliAuth{}, nil, "wallet"), "db3:1521|x||c##monitor|-||[[SSL enable] [WALLET /w]]") // 월렛 인증은 묻지 않는다
	check(one("u@db9:1521:SID1", cliAuth{}, nil, "db9/SID1"), "db9:1521||SID1|u|typed||[]")
	p := "p"
	check(one("u@db9:1521:SID1", cliAuth{service: "svc", password: &p, role: "sysdba", user: "sys"}, nil, "db9/SID1"), "db9:1521|svc||sys|p|sysdba|[]")
	// 주소의 비밀번호는 그 주소의 사용자에게만 쓴다
	check(one("oracle://a:pa@h/x", cliAuth{}, nil, "h/x"), "h:1521|x||a|pa||[]")
	check(one("oracle://a:pa@h/x", cliAuth{user: "b"}, nil, "h/x"), "h:1521|x||b|typed||[]")

	cfg = &config{}
	check(get(nil, nil, cliAuth{}, map[string]string{"ORACLE_SERVER": "u@db7/s"}, "db7/s")[0], "db7:1521|s||u|typed||[]")
	for _, spec := range []string{"u@h", "h/x", "@nope", ""} { // 서비스 없음, 사용자 없음, 없는 그룹, 대상 없음
		names := []string{spec}
		if spec == "" {
			names = nil
		}
		if _, err := resolve(names, nil, cfg, cliAuth{}, passwords(nil, "x")); err == nil {
			t.Errorf("%q: expected an error", spec)
		}
	}
	if _, err := resolve([]string{"u@h/x"}, nil, cfg, cliAuth{}, passwords(nil, "")); err == nil || !strings.Contains(err.Error(), "no password") {
		t.Error("empty password:", err)
	}
}

func TestConfigErrors(t *testing.T) {
	for _, text := range []string{
		"[server:x]\nserver = h/x\npassword = no\n", "[server:x]\nserver = oracle://u:pw@h/x\n", "[server:x]\nserver = oracle://h/x?wallet_password=x\n",
		"[server:x]\nserver = h/x\noptions = WALLET PASSWORD=x\n", "[server:x]\nserver = h/x\noptions = TRACE FILE=x\n",
		"[server:x]\nserver = h/x\noptions = oops\n", "[server:x]\nsrv = h\n", "[server:x]\n", "[defaults]\nmode = Z\n", "[defaults]\nrole = king\n", "[weird]\n",
	} {
		if _, err := loadConfig(writeConfig(t, text)); err == nil {
			t.Errorf("%q: expected an error", text)
		}
	}
}

func TestExampleConfig(t *testing.T) {
	if _, err := loadConfig("../../packaging/ini/oracletop.ini.example"); err != nil {
		t.Error(err)
	}
}

func TestSQLFiles(t *testing.T) {
	files, _ := sqlFiles.ReadDir("sql")
	for _, f := range files {
		text := sql(strings.TrimSuffix(f.Name(), ".sql"))
		if !strings.HasPrefix(text, "/* oracletop */") || strings.HasSuffix(text, ";") {
			t.Error(f.Name(), "must start with the marker and have no trailing semicolon")
		}
		low := strings.ToLower(text)
		for _, paid := range []string{"active_session_history", "dba_hist", "cdb_hist", "sql_monitor", "sql_plan_monitor", "dbms_workload", "dba_advisor", "addm"} {
			if strings.Contains(low, paid) {
				t.Errorf("%s uses %s, which needs a separately licensed pack", f.Name(), paid)
			}
		}
	}
	for _, mode := range []byte{Queries, Locks} {
		for _, idle := range []bool{false, true} {
			if s := sessionsSQL(mode, idle); strings.ContainsAny(s, "{}") || strings.Contains(s, ".s.") {
				t.Error(s)
			}
		}
	}
}

func TestErrors(t *testing.T) {
	ora := func(code int, text string) error { return &network.OracleError{ErrCode: code, ErrMsg: text} }
	e := ora(942, "ORA-00942: table or view \"SYS\".\"X\" does not exist\nHelp: https://docs.oracle.com/error-help/db/ora-00942/")
	if s := shortErr(fmt.Errorf("x: %w", e)); s != `x: ORA-00942: table or view "SYS"."X" does not exist` {
		t.Error(s)
	}
	for err, lost := range map[error]bool{e: false, ora(31, ""): false, ora(28, ""): true, ora(3113, ""): true, ora(12514, ""): true,
		errors.New("EOF"): true, errors.Join(context.DeadlineExceeded, ora(1013, "")): true} {
		if connectionLost(err) != lost {
			t.Error(err, lost)
		}
	}
	if s := shortErr(errors.Join(context.DeadlineExceeded, ora(1013, "x"))); s != "timeout expired" {
		t.Error(s)
	}
	for msg, want := range map[string]string{
		"cannot connect: ORA-01017: invalid credential":                "login failed",
		"cannot connect: ORA-28000: The account is locked.":            "locked",
		"cannot connect: ORA-12514: TNS:listener does not know":        "lsnrctl",
		"server query failed: ORA-00942: table or view does not exist": "SELECT_CATALOG_ROLE",
		"cannot connect: timeout expired":                              "firewall",
		"something else":                                               "cannot query db1",
	} {
		if got := friendlyError("db1", errors.New(msg)); !strings.Contains(got, want) {
			t.Errorf("%s → %s", msg, got)
		}
	}
	// 잘못된 주소의 오류에 비밀번호가 나오지 않는다
	pw := "secret"
	if err := checkURL(ConnectOpts{Host: "bad host\x7f", Port: 1, User: "u", Password: &pw}); err != nil && strings.Contains(err.Error(), pw) {
		t.Error(err)
	}
}

var testStart = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// testStatus는 hsecs(1/100초)가 흐른 시점의 상태다.
func testStatus(hsecs int64, stats map[string]int64, waits ...*grid.Doc) *grid.Doc {
	metrics := []*grid.Doc{
		grid.D("k", "time", "n", "DB time", "v", hsecs*5000), grid.D("k", "time", "n", "DB CPU", "v", hsecs*2000), // 0.5, 0.2 세션
		grid.D("k", "os", "n", "BUSY_TIME", "v", hsecs), grid.D("k", "os", "n", "IDLE_TIME", "v", hsecs*3), grid.D("k", "os", "n", "NUM_CPUS", "v", int64(8)),
		grid.D("k", "sess", "n", "user", "v", int64(5)), grid.D("k", "max", "n", "sessions", "v", int64(472)), grid.D("k", "txn", "n", "open", "v", int64(2)),
		grid.D("k", "sga", "n", "Maximum SGA Size", "v", int64(1<<30)), grid.D("k", "pga", "n", "total PGA allocated", "v", int64(200<<20)),
		grid.D("k", "pga", "n", "aggregate PGA target parameter", "v", int64(100<<20)),
	}
	for k, v := range stats {
		metrics = append(metrics, grid.D("k", "stat", "n", k, "v", v))
	}
	return parseStatus(grid.D("instance_name", "ORCL1", "version", "19.0.0.0.0", "version_full", "19.22.0.0.0", "edition", "EE", "startup_time", testStart,
		"uptime", float64(hsecs)/100, "hsecs", hsecs, "database_role", "PRIMARY", "open_mode", "READ WRITE", "db_unique_name", "orcl", "container", "CDB$ROOT"),
		metrics, waits)
}

func wait(event, class string, n, us, fgUs int64) *grid.Doc {
	return grid.D("event", event, "wait_class", class, "total_waits", n, "time_waited_micro", us, "time_waited_micro_fg", fgUs)
}

func near(a *float64, b float64) bool { return a != nil && *a > b-1e-6 && *a < b+1e-6 }

func TestGaugesAndRates(t *testing.T) {
	a := testStatus(1000, map[string]int64{"execute count": 100, "consistent gets": 1000, "physical reads cache": 0},
		wait("log file sync", "Commit", 10, 1000, 1000), wait("SQL*Net message from client", "Idle", 1, 1e9, 1e9))
	b := testStatus(1200, map[string]int64{"execute count": 300, "consistent gets": 2000, "physical reads cache": 100},
		wait("log file sync", "Commit", 20, 41000, 41000), wait("SQL*Net message from client", "Idle", 2, 9e9, 9e9), wait("new event", "Other", 5, 1e9, 1e9))
	g := newGauges(b)
	if g.version != "19.22 EE" || g.roleMode() != "PRIMARY" || g.cpus != 8 || g.sessions != 5 || !near(g.sessionMax, 472) || g.txns != 2 || g.sga != 1<<30 {
		t.Errorf("%+v", g)
	}
	r := newRates(b, a)
	if r.dt != 2 || r.per("execute count") != 100 || r.avgSessions("DB time") != 0.5 || !near(r.hostCPU(), 25) || !near(r.hitRatio(), 90) ||
		r.waitMs != 20 || r.topWait != "log file sync" || !near(r.avgWait("log file sync"), 4) || r.avgWait("none") != nil {
		t.Errorf("%+v", r)
	}
	if newRates(a, a) != nil || newRates(a, nil) != nil {
		t.Error("rates without two samples")
	}
	// v$timer가 처음으로 돌아가도 이어진다. 재시작이나 다른 인스턴스(서비스 이동)는 비교하지 않는다.
	a.Set("hsecs", int64(1<<32-100))
	b.Set("hsecs", int64(100))
	if r := newRates(b, a); r == nil || r.dt != 2 {
		t.Error("timer wrap", r)
	}
	a.Set("hsecs", int64(5000))
	if r := newRates(b, a); r != nil {
		t.Error("clock went back", r)
	}
	a.Set("hsecs", int64(50))
	b.Set("instance_name", "ORCL2")
	if newRates(b, a) != nil {
		t.Error("rates over two instances")
	}
	b.Set("instance_name", "ORCL1")
	b.Set("startup_time", testStart.Add(time.Hour))
	if newRates(b, a) != nil {
		t.Error("rates over a restart")
	}
	b.Set("open_mode", "READ ONLY WITH APPLY")
	b.Set("database_role", "PHYSICAL STANDBY")
	if g := newGauges(b); g.roleMode() != "PHYSICAL STANDBY (read only with apply)" || !g.isStandby() {
		t.Error(g.roleMode())
	}
}

func testSession(sid, blockedBy int64, kv ...any) Session {
	d := grid.D("sid", sid, "serial", sid*10, "inst_id", int64(1), "status", "ACTIVE", "type", "USER", "last_call_et", int64(3), "state", "WAITED SHORT TIME")
	if blockedBy != 0 {
		d = d.With("blocking_session", blockedBy, "blocking_instance", int64(1), "event", "enq: TX - row lock contention", "wait_class", "Application",
			"state", "WAITING", "wait_micro", sid*1000, "p1", int64(1415053318), "row_wait_obj", int64(77))
	}
	s := newSession(d.With(kv...))
	s.Text = fmt.Sprintf("SELECT %d FROM dual", sid)
	return s
}

func TestSession(t *testing.T) {
	s := testSession(7, 9)
	if s.LockMode != "X" || s.ObjectID != 77 || s.Blocker != "9" || !s.isBlocked() || *s.WaitMs != 7 || s.isIdle() || s.ID == s.BlockedBy {
		t.Errorf("%+v", s)
	}
	if s = testSession(7, 9, "blocking_instance", int64(2)); s.Blocker != "9@2" || s.BlockedBy != sessionID(2, 9) {
		t.Errorf("%+v", s)
	}
	if s = testSession(7, 9, "event", "enq: TM - contention", "p1", int64(1414332419), "p2", int64(88)); s.LockMode != "RX" || s.ObjectID != 88 {
		t.Errorf("%+v", s)
	}
	if s = testSession(7, 0); s.Wait != "ON CPU" || s.Secs != 3 || s.isBlocked() {
		t.Errorf("%+v", s)
	}
	if s = testSession(7, 0, "sql_secs", 12.5); s.Secs != 12.5 {
		t.Errorf("%+v", s)
	}
	idle := func(kv ...any) bool { s := testSession(7, 0, kv...); return s.isIdle() }
	if !idle("status", "INACTIVE") || !idle("type", "BACKGROUND") || idle("status", "KILLED") ||
		!idle("wait_micro", int64(1), "wait_class", "Idle", "event", "PX Deq: Execution Msg") ||
		idle("wait_micro", int64(1), "wait_class", "Idle", "event", "PL/SQL lock timer") {
		t.Error("isIdle")
	}
	if s = testSession(7, 0, "type", "BACKGROUND"); s.killTarget() != nil {
		t.Error("a background process must not be killable")
	}
	if n := len(blockingChains([]Session{testSession(1, 2), testSession(2, 1)})); n != 2 { // 순환
		t.Error(n)
	}
	// RAC: 인스턴스마다 같은 SID가 있어도 섞이지 않는다
	same := []Session{testSession(7, 0, "inst_id", int64(2)), testSession(7, 7, "blocking_instance", int64(2)), testSession(8, 7)}
	if c := blockingChains(same); len(c) != 3 || c[0].Index != 0 || c[0].Blocking != 2 || c[1].Index != 1 || c[2].Index != 2 || c[2].Depth != 2 {
		t.Errorf("%+v", c)
	}
	for _, x := range []struct {
		in   float64
		want string
	}{{0, ""}, {3, "SELECT"}, {189, "MERGE"}, {999, "#999"}} {
		if got := commandName(x.in); got != x.want {
			t.Error(got)
		}
	}
}

func TestKillSQL(t *testing.T) {
	for _, x := range []struct {
		t    grid.KillTarget
		want string
	}{
		{grid.KillTarget{ID: 7, Data: killData{9, 2}}, "ALTER SYSTEM KILL SESSION '7,9,@2' IMMEDIATE"},
		{grid.KillTarget{ID: 7, Data: killData{serial: 9}}, "ALTER SYSTEM KILL SESSION '7,9' IMMEDIATE"},
		{grid.KillTarget{ID: 7, Data: killData{9, 1}, Action: actionCancel}, "ALTER SYSTEM CANCEL SQL '7,9,@1'"},
	} {
		if got, err := killSQL(x.t); err != nil || got != x.want {
			t.Error(got, err)
		}
	}
	for _, bad := range []grid.KillTarget{{}, {ID: 7}, {ID: 7, Data: killData{0, 1}}, {Data: killData{1, 1}}} {
		if s, err := killSQL(bad); err == nil {
			t.Error(s)
		}
	}
}

func press(a *core.App, ks ...string) (act core.Action) {
	for _, k := range ks {
		act = a.HandleKey(k)
	}
	return act
}

func TestKillKeys(t *testing.T) {
	a := core.NewApp(Spec, []string{"a"}, Queries, 1, false)
	a.Cur().Apply(&Snapshot{mode: Queries, status: testStatus(1000, nil), hasSession: true,
		sessions: []Session{testSession(51, 0), testSession(52, 0, "last_call_et", int64(99)), testSession(9, 0, "status", "INACTIVE")}})
	tb := a.Table()
	if len(tb.Rows) != 2 || tb.Rows[0].Cells[0].Text != "52" || !strings.Contains(tb.Title, "1 idle hidden") {
		t.Error(tb.Title, len(tb.Rows))
	}
	for key, want := range map[string]string{"k": "KILL session 52,520@1?", "x": "cancel the running SQL of session 52,520@1?"} {
		press(a, key)
		buf := core.NewBuffer(120, 20)
		core.Draw(a, buf, &core.UIState{})
		if !strings.Contains(buf.Text(), want) {
			t.Error(buf.Text())
		}
		press(a, "n")
		if a.Message() != Spec.KillCancelled {
			t.Error(a.Message())
		}
	}
	if act := press(a, "x", "y"); !strings.Contains(fmt.Sprintf("%+v", act), actionCancel) {
		t.Errorf("cancel was not requested: %+v", act)
	}
}

func TestLocksTable(t *testing.T) {
	s := newServer("a").(*server)
	s.Apply(&Snapshot{mode: Locks, status: testStatus(1000, nil), hasSession: true, sessions: []Session{
		testSession(3, 2), testSession(2, 1), testSession(1, 0, "status", "INACTIVE"), testSession(5, 1, "inst_id", int64(2)),
	}})
	tb := locksTable(s)
	var got []string
	for _, r := range tb.Rows {
		got = append(got, r.Cells[0].Text+"|"+r.Cells[2].Text+"|"+r.Cells[3].Text)
	}
	want := []string{"1@1||3", "  └ 2@1|1|1", "    └ 3@1|2|", "  └ 5@2|1@1|"}
	if !slices.Equal(got, want) || tb.Rows[0].Tone != grid.Bad || !strings.HasPrefix(tb.Title, "4 sessions in 1 blocking chains") {
		t.Errorf("%q %s", got, tb.Title)
	}
}

func TestWaitsTable(t *testing.T) {
	s := newServer("a").(*server)
	for _, n := range []int64{0, 1} {
		s.Apply(&Snapshot{mode: Waits, status: testStatus(1000+n*200, nil,
			wait("log file sync", "Commit", 10+n*10, 1000+n*40000, 1000+n*40000), wait("log file parallel write", "System I/O", 5+n*5, 5000+n*20000, 0),
			wait("pmon timer", "Idle", 5, 1e9, 0))})
	}
	find := func(tb *grid.Table, name string) []string {
		for _, r := range tb.Rows {
			if r.Cells[0].Text == name {
				var out []string
				for _, c := range r.Cells[1:7] {
					out = append(out, c.Text)
				}
				return out
			}
		}
		return nil
	}
	tb := waitsTable(s, false)
	if got := find(tb, "log file sync"); !slices.Equal(got, []string{"Commit", "20.0", "9.1%", "5.0", "4.00ms", "0"}) {
		t.Errorf("%q", got)
	}
	if got := find(tb, "DB CPU"); got[1] != "200" || got[2] != "90.9%" {
		t.Errorf("%q", got)
	}
	if got := find(tb, "log file parallel write"); got[1] != "0" || got[5] != "10.0" {
		t.Errorf("%q", got)
	}
	if find(tb, "pmon timer") != nil || find(waitsTable(s, true), "pmon timer") == nil {
		t.Error("idle waits")
	}
}

func TestDataGuard(t *testing.T) {
	for in, want := range map[string]float64{"+00 00:00:05": 5, "+01 02:03:04": 93784, "-00 00:00:01": -1, "+00 00:00:01.5": 1.5} {
		if got := intervalSecs(in); !near(got, want) {
			t.Error(in, got)
		}
	}
	if intervalSecs("") != nil || intervalSecs("x") != nil {
		t.Error("missing interval")
	}
	rows, lag := standbyRows("stby", []*grid.Doc{
		grid.D("name", "transport lag", "value", "+00 00:00:02", "source_db_unique_name", "prim"), grid.D("name", "apply lag", "value", "+00 00:01:00"),
	}, []*grid.Doc{grid.D("name", "MRP0", "role", "managed recovery", "action", "APPLYING_LOG", "seq", int64(90), "block", int64(5), "block_count", int64(100))})
	if !near(lag, 60) || len(rows) != 2 || rows[0].Bad || rows[0].Note != "from prim" || rows[1].Note != "block 5 of 100" {
		t.Errorf("%+v %v", rows, lag)
	}
	if rows, lag = standbyRows("stby", nil, nil); lag != nil || !rows[0].Bad {
		t.Errorf("%+v", rows)
	}
	dest := func(kv ...any) ReplRow {
		return destRows([]*grid.Doc{grid.D("dest_id", int64(2), "db_unique_name", "stby", "status", "VALID", "gap_status", "NO GAP", "archived_seq", int64(90), "applied_seq", int64(88),
			"synchronization_status", "OK").With(kv...)})[0]
	}
	if r := dest(); r.Bad || r.Note != "NO GAP, OK" || *r.Applied != 88 {
		t.Errorf("%+v", r)
	}
	if !dest("gap_status", "RESOLVABLE GAP").Bad || !dest("status", "ERROR").Bad || dest("error", "ORA-12541: no listener").Note != "ORA-12541: no listener" {
		t.Error("bad destinations")
	}

	// 전체 서버 화면의 지연
	s := newServer("a").(*server)
	st := testStatus(1000, nil)
	st.Set("database_role", "PHYSICAL STANDBY")
	s.Apply(&Snapshot{mode: Overview, status: st, repl: &ReplStatus{Rows: rows, Lag: grid.OptPct(30, 100)}})
	if tb := overview([]core.Server{s}); tb.Rows[0].Cells[14].Text != "30s" || tb.Rows[0].Tone != grid.Warn {
		t.Errorf("%+v", tb.Rows[0])
	}
	if h := overviewHeader([]core.Server{s}); !strings.Contains(h[0], "max apply lag 30s") {
		t.Error(h)
	}
}

func TestSpace(t *testing.T) {
	s := newSpace(grid.D("tablespace_name", "USERS", "contents", "PERMANENT", "status", "ONLINE", "bytes", int64(100), "max_bytes", int64(1000), "used_bytes", int64(90),
		"limit_bytes", int64(1000), "autoextend", "YES"))
	if !near(s.UsedPct, 9) || !s.AutoExtend {
		t.Errorf("%+v", s)
	}
	if s = newSpace(grid.D("tablespace_name", "OFF", "bytes", nil)); s.UsedPct != nil { // 오프라인이면 사용량을 모른다
		t.Errorf("%+v", s)
	}
	if s = newFRA(grid.D("name", "/fra", "space_limit", int64(100), "space_used", int64(90), "space_reclaimable", int64(50))); !near(s.UsedPct, 40) {
		t.Errorf("%+v", s)
	}
}

// TestTexts는 처음 보는 문장만 서버에서 읽고, 캐시가 차면 비우는지 본다.
func TestTexts(t *testing.T) {
	c := NewCollector(ConnectOpts{})
	calls, next := 0, []*grid.Doc{}
	c.replay = func(string) ([]*grid.Doc, error) { calls++; return next, nil }
	rows := []*grid.Doc{grid.D("sql_id", "a"), grid.D("prev_sql_id", "b"), grid.D("sql_id", nil)}
	next = []*grid.Doc{grid.D("sql_id", "a", "sql_fulltext", "SELECT\n1 \x00"), grid.D("sql_id", "b", "sql_fulltext", "SELECT 2")}
	c.addTexts(context.Background(), rows)
	if calls != 1 || rows[0].Str("sql_text") != "SELECT\n1" || rows[1].Str("sql_text") != "SELECT 2" || rows[2].Get("sql_text") != nil {
		t.Error(calls, rows[0], rows[1])
	}
	c.addTexts(context.Background(), rows)
	if calls != 1 {
		t.Error("cached texts were read again")
	}
	var many []*grid.Doc
	for i := range textBatch*2 + 1 {
		many = append(many, grid.D("sql_id", fmt.Sprint("x", i)))
	}
	if c.addTexts(context.Background(), many); calls != 4 {
		t.Error("batches:", calls-1)
	}
	for i := range textCacheSize {
		c.texts[fmt.Sprint("y", i)] = "z"
	}
	c.addTexts(context.Background(), []*grid.Doc{grid.D("sql_id", "a"), grid.D("sql_id", "new")})
	if len(c.texts) > 10 || c.texts["a"] == "" {
		t.Error("cache was not reset:", len(c.texts))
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
	for _, ticks := range []int64{1000, 1200} {
		a.Cur().Apply(&Snapshot{mode: Status, status: testStatus(ticks, nil), repl: &ReplStatus{Err: "nope"}, hasSpaces: true, spaces: []Space{{Name: "x"}},
			hasFiles: true, files: []FileRaw{{}}, hasQueries: true, queries: []SQLRaw{{}}, memory: &memory{undo: grid.NewDoc(), redo: []*grid.Doc{grid.NewDoc()}}})
		check()
	}
	a.Cur().Apply(&Snapshot{mode: Status, status: grid.NewDoc()}) // 빈 상태
	check()
}
