package pg

import (
	"crypto/tls"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

func passwords(env map[string]string) *core.PasswordSource {
	return &core.PasswordSource{Service: AppName, Getenv: func(k string) string { return env[k] }, DefaultUser: defaultUser}
}

func mustAddr(t *testing.T, spec string) address {
	t.Helper()
	a, err := parseAddress(spec)
	if err != nil {
		t.Fatalf("%s: %v", spec, err)
	}
	return a
}

func TestParseAddress(t *testing.T) {
	for spec, want := range map[string][4]string{ // host, port, user, dbname
		"":                                      {},
		"db1":                                   {"db1"},
		"mon@db1:5433/app":                      {"db1", "5433", "mon", "app"},
		"[::1]:5432":                            {"::1", "5432"},
		"fe80::1":                               {"fe80::1"},
		"postgres@/var/run/postgresql:5433":     {"/var/run/postgresql", "5433", "postgres"},
		"h1:5432,h2:5433":                       {"h1,h2", "5432,5433"},
		"h1,h2":                                 {"h1,h2"},
		"postgres:///app?host=/tmp&port=5434":   {"/tmp", "5434", "", "app"},
		"postgresql://%2Fvar%2Frun:5433/app":    {"/var/run", "5433", "", "app"},
		"POSTGRESQL://u@[::1]:5433/a%20b?user=": {"::1", "5433", "", "a b"},
	} {
		a := mustAddr(t, spec)
		if got := [4]string{a.host, a.port, a.user, a.dbname}; got != want {
			t.Errorf("%q: got %q want %q", spec, got, want)
		}
	}
	for _, spec := range []string{"db1:abc", "mon@", ":5432", "[::1", "postgresql://db1?sslmode=bogus"} {
		if _, err := parseAddress(spec); err == nil {
			t.Errorf("%q: expected an error", spec)
		}
	}
	a := mustAddr(t, "postgresql://mon:p%40s+s@db1/app?sslmode=require&target_session_attrs=read-write&options=-c+a%3Db")
	if *a.password != "p@s+s" || a.sslmode != "require" ||
		!reflect.DeepEqual(a.params, map[string]string{"target_session_attrs": "read-write", "options": "-c a=b"}) {
		t.Errorf("uri: %+v", a)
	}
	if s := maskAddress("postgresql://mon:secret@db1/x?a=1&password=secret"); strings.Contains(s, "secret") {
		t.Error(s)
	}
}

func TestParseParams(t *testing.T) {
	got, err := parseParams(`sslrootcert=/a/b.crt; options='-c work_mem=64MB' x='it\'s'`)
	want := map[string]string{"sslrootcert": "/a/b.crt", "options": "-c work_mem=64MB", "x": "it's"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%v %v", got, err)
	}
	for _, v := range []string{"password=x", "garbage"} {
		if _, err := parseParams(v); err == nil {
			t.Errorf("%q: expected an error", v)
		}
	}
}

const ini = `
[defaults]
interval = 1.5
mode = l
user = monitor            ; 기본 사용자
sslmode = prefer
params = connect_timeout=3
default = prod

[server:primary]
server = pg1.example.com:5432
groups = prod
expand = replicas

[server:dw]
server = postgresql://etl@dw1/warehouse?sslmode=require
groups = prod, analytics
password_env = DW_PW

[server:local]
server = /var/run/postgresql   ; 소켓
user =                    ; 빈 값
`

func writeConfig(t *testing.T, text string) string {
	p := filepath.Join(t.TempDir(), "pt.ini")
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConfigResolve(t *testing.T) {
	cfg, err := loadConfig(writeConfig(t, ini))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Interval != 1.5 || cfg.Mode != Locks || !slices.Equal(cfg.GroupNames(), []string{"prod", "analytics"}) {
		t.Errorf("%+v", cfg)
	}
	pw := passwords(map[string]string{"DW_PW": "dwsecret", "POSTGRESQLTOP_PASSWORD_PRIMARY": "psecret"})
	ts, err := resolve(nil, nil, cfg, cliAuth{}, pw)
	if err != nil || len(ts) != 2 {
		t.Fatal(ts, err)
	}
	check := func(got target, label string, expand bool, want ConnectOpts, password string) {
		t.Helper()
		if core.Deref(got.opts.Password) != password || (password == "") != (got.opts.Password == nil) {
			t.Errorf("%s: password %q", label, core.Deref(got.opts.Password))
		}
		got.opts.Password = nil
		if want.Params == nil {
			want.Params = map[string]string{"connect_timeout": "3"}
		}
		if got.label != label || got.expand != expand || !reflect.DeepEqual(got.opts, want) {
			t.Errorf("%s: got %+v want %+v", label, got, want)
		}
	}
	check(ts[0], "primary", true, ConnectOpts{Host: "pg1.example.com", Port: "5432", User: "monitor", SSLMode: "prefer"}, "psecret")
	check(ts[1], "dw", false, ConnectOpts{Host: "dw1", User: "etl", DBName: "warehouse", SSLMode: "require"}, "dwsecret")

	// 빈 user = libpq 기본 사용자, 비밀번호는 묻지 않고 드라이버에 맡긴다
	ts, _ = resolve([]string{"local"}, nil, cfg, cliAuth{}, passwords(nil))
	check(ts[0], "local", false, ConnectOpts{Host: "/var/run/postgresql", SSLMode: "prefer"}, "")
	// CLI가 이긴다
	p := "pw"
	ts, _ = resolve([]string{"@analytics"}, nil, cfg, cliAuth{user: "u", password: &p, port: "6000", dbname: "d"}, pw)
	check(ts[0], "dw", false, ConnectOpts{Host: "dw1", Port: "6000", User: "u", DBName: "d", SSLMode: "require"}, "pw")
	// 설정에 없는 이름은 주소, 같은 대상은 한 번만
	ts, _ = resolve([]string{"other:5555", "other:5555"}, nil, cfg, cliAuth{}, pw)
	if len(ts) != 1 || ts[0].label != "other:5555" {
		t.Errorf("%+v", ts)
	}
	if _, err := resolve([]string{"@nope"}, nil, cfg, cliAuth{}, pw); err == nil {
		t.Error("@nope")
	}
	if _, err := resolve(nil, []string{"nope"}, cfg, cliAuth{}, pw); err == nil {
		t.Error("-g nope")
	}
	if d := describe(cfg); !strings.Contains(d, "replicas") || !strings.Contains(d, "(default)") {
		t.Error(d)
	}
	ts, _ = resolve(nil, nil, &config{}, cliAuth{}, passwords(map[string]string{"PGHOST": "pgh", "PGPORT": "5999"}))
	if ts[0].label != "pgh:5999" || ts[0].opts.Host != "" {
		t.Errorf("%+v", ts[0])
	}
}

func TestConfigErrors(t *testing.T) {
	for text, want := range map[string]string{
		"[server:a]\nserver = h\npassword = x\n":           "passwords",
		"[server:a]\nserver = postgresql://u:pw@h/\n":      "passwords",
		"[server:a]\nserver = h\nparams = password=x\n":    "params",
		"[server:a]\nserver = h\nhots = x\n":               "unknown key",
		"[srv:a]\nserver = h\n":                            "unknown section",
		"[server:a]\ngroups = x\n":                         "required",
		"[defaults]\nsslmode = maybe\n":                    "sslmode",
		"[defaults]\nidle = maybe\n":                       "yes/no",
		"[server:a]\nserver = h\n[server:a]\nserver = h\n": "already exists",
		"server = h\n":                                     "no section",
	} {
		if _, err := loadConfig(writeConfig(t, text)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", text, err)
		}
	}
	if _, err := loadConfig("missing.ini"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Error(err)
	}
}

func TestExampleConfig(t *testing.T) {
	cfg, err := loadConfig("../../packaging/ini/postgresqltop.ini.example")
	if err != nil {
		t.Fatal(err)
	}
	if s := cfg.Server("prod-dw"); s == nil || s.Own.params["sslrootcert"] != "/etc/ssl/dw-ca.crt" || len(cfg.Servers) != 3 {
		t.Errorf("%+v", cfg)
	}
}

func TestConnConfig(t *testing.T) {
	p := `p 'w\`
	cfg, err := connConfig(ConnectOpts{Host: "h1,h2", Port: "5433,", User: `o'x\`, Password: &p, SSLMode: "require",
		Params: map[string]string{"keepalives": "1", "gssencmode": "prefer", "ssl_min_protocol_version": "TLSv1.3", "application_name": "x"}})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Host != "h1" || cfg.Port != 5433 || cfg.User != `o'x\` || cfg.Password != p || cfg.Database != "postgres" ||
		cfg.TLSConfig.MinVersion != tls.VersionTLS13 || cfg.ConnectTimeout != 5*time.Second || cfg.RuntimeParams["application_name"] != "x" {
		t.Errorf("%+v", cfg)
	}
	if f := cfg.Fallbacks; len(f) == 0 || f[0].Host != "h2" || f[0].Port != 5432 || f[0].TLSConfig.MinVersion != tls.VersionTLS13 {
		t.Errorf("%+v", f)
	}
	if len(cfg.RuntimeParams) != 2 { // application_name, client_encoding
		t.Error(cfg.RuntimeParams)
	}
	for _, k := range []string{"sslcrl", "requirepeer", "hostaddr"} {
		if _, err := connConfig(ConnectOpts{Params: map[string]string{k: "x"}}); err == nil {
			t.Error(k, "must not be ignored silently")
		}
	}
	_, err = connConfig(ConnectOpts{Password: &p, Params: map[string]string{"connect_timeout": "abc"}})
	if err == nil || strings.Contains(err.Error(), p) {
		t.Error(err)
	}
}

func TestVersionSpecificSQL(t *testing.T) {
	has := func(sql, part string, want bool) {
		t.Helper()
		if strings.Contains(sql, part) != want {
			t.Errorf("%q in SQL: want %v", part, want)
		}
	}
	has(statusSQL(170000), "pg_stat_checkpointer", true)
	has(statusSQL(160000), "pg_stat_checkpointer", false)
	has(statusSQL(160000), "FROM pg_stat_wal)", true)
	has(statusSQL(130000), "FROM pg_stat_wal)", false)
	has(statementsSQL(130000, "public"), "total_exec_time", true)
	has(statementsSQL(130000, "public"), "toplevel", false)
	has(statementsSQL(120000, "public"), "total_time", true)
	has(statementsSQL(160000, `we"ird`), `"we""ird".pg_stat_statements`, true)
	has(slotsSQL(120000), "s.wal_status", false)
	has(receiverSQL(100000), "sender_host", false)
	for _, s := range []string{statusSQL(170000), sessionsSQL("true", true), settingsSQL(), slotsSQL(130000), receiverSQL(130000)} {
		if strings.Contains(strings.ReplaceAll(s, "'{}'", ""), "{") {
			t.Error("placeholder left in SQL:", s)
		}
	}
}

func TestDecode(t *testing.T) {
	for _, c := range []struct {
		oid  uint32
		in   string
		want string
	}{
		{16, "t", "True"}, {23, "-5", "-5"}, {701, "3", "3.0"}, {701, "1e+20", "1e+20"}, {1700, "3.000", "3"},
		{1700, "1.50", "1.5"}, {1007, "{1,2}", "[1,2]"}, {1007, "{}", "[]"}, {28, "740", "740"}, {25, "a\xffb", "a�b"},
	} {
		if got := grid.Compact(decode(c.oid, []byte(c.in))); got != c.want {
			t.Errorf("decode(%d, %q) = %q, want %q", c.oid, c.in, got, c.want)
		}
	}
	d := decode(114, []byte(`{"z":1,"a":{"b":1.5},"l":[1,null,"x"]}`)).(*grid.Doc)
	if !slices.Equal(d.Keys(), []string{"z", "a", "l"}) || d.Num("a", "b") != 1.5 || grid.Compact(d.Get("l")) != `[1,null,"x"]` {
		t.Error(grid.Pretty(d))
	}
	if decode(23, nil) != nil {
		t.Error("NULL")
	}
}

func TestBlockingCycleTerminates(t *testing.T) {
	ss := []Session{{PID: 1, Blockers: []int64{2}}, {PID: 2, Blockers: []int64{1}}, {PID: 3, Blockers: []int64{3}}}
	if got := blockingChains(ss); len(got) != 3 {
		t.Errorf("%+v", got)
	}
}

func newApp(names ...string) *core.App { return core.NewApp(Spec, names, Queries, 1, false) }

func testStatus(sec, commits float64) *grid.Doc {
	return grid.D("version", "16.4", "version_num", int64(160004), "now", 1.7e9+sec, "start_time", 1.6e9, "cluster_name", "pg1",
		"port", int64(5432), "db", grid.D("commits", commits), "act", grid.D("total", int64(3)), "waits", grid.D("CPU", int64(1)))
}

func testSession(pid int64, secs float64, kv ...any) Session {
	d := grid.D("pid", pid, "state", "active", "backend_type", "client backend", "query_secs", secs, "state_secs", secs, "query", "SELECT 1")
	for i := 0; i < len(kv); i += 2 {
		d.Set(kv[i].(string), kv[i+1])
	}
	return newSession(d)
}

func keys(a *core.App, ks ...string) (act core.Action) {
	for _, k := range ks {
		act = a.HandleKey(k)
	}
	return act
}

func TestKeys(t *testing.T) {
	a := newApp("db1")
	sessions := []Session{testSession(51, 1), testSession(52, 50), testSession(54, 9, "state", "idle"), testSession(55, 7, "state", "idle in transaction")}
	a.OnMessage(core.SnapshotMsg{Snap: &Snapshot{mode: Queries, status: testStatus(1, 0), sessions: sessions, hasSession: true}})
	pids := func() string {
		var out []string
		for _, r := range a.Table().Rows {
			out = append(out, r.Cells[0].Text)
		}
		return strings.Join(out, " ")
	}
	if pids() != "52 55 51" {
		t.Fatal(pids())
	}
	kill := func(act core.Action, want string) {
		t.Helper()
		k, ok := act.Command.(core.Kill)
		if !ok || k.Target.ID != 52 || k.Target.Action != want {
			t.Errorf("%+v", act)
		}
	}
	kill(keys(a, "k", "y"), "terminate")
	kill(keys(a, "x", "Y"), "cancel")
	for _, no := range []string{"n", "ENTER", "ESC", " "} { // 확인하지 않으면 아무것도 하지 않는다
		if act := keys(a, "k", no); act.Kind != core.ActNone || a.Input != nil {
			t.Errorf("%s: %+v", no, act)
		}
	}
	if keys(a, "r"); pids() != "51 55 52" {
		t.Error(pids())
	}
	if keys(a, "i"); pids() != "51 55 54 52" {
		t.Error(pids())
	}
	if keys(a, "f", "i", "d", "l", "e", "ENTER"); pids() != "55 54" {
		t.Error(pids())
	}
	if act := keys(a, "s", "BACKSPACE", "2", ".", "5", "ENTER"); act.Kind != core.ActSettings || a.Interval != 2.5 {
		t.Errorf("%+v %v", act, a.Interval)
	}
	if act := keys(a, "s", "BACKSPACE", "BACKSPACE", "BACKSPACE", "n", "a", "n", "ENTER"); act.Kind != core.ActNone || a.Interval != 2.5 {
		t.Error("nan interval accepted")
	}
	if act := keys(a, "L"); act.Kind != core.ActSettings || len(a.Cur().(*server).sessions) != 0 {
		t.Error("mode switch must clear sessions")
	}
	// 늦게 도착한 이전 모드의 세션 목록은 버린다
	a.OnMessage(core.SnapshotMsg{Snap: &Snapshot{mode: Queries, status: testStatus(2, 0), sessions: sessions, hasSession: true}})
	if len(a.Cur().(*server).sessions) != 0 {
		t.Error("stale sessions applied")
	}
	if keys(a, "q").Kind != core.ActQuit || keys(a, "?", "CTRL_C").Kind != core.ActQuit {
		t.Error("quit")
	}
}

func TestOverviewAndPicker(t *testing.T) {
	a := core.NewApp(Spec, []string{"prod/db1", "prod/db2", "stage"}, Overview, 1, false)
	for sec := 1.0; sec <= 2; sec++ {
		for i := range 2 {
			a.OnMessage(core.SnapshotMsg{Server: i, Snap: &Snapshot{mode: Overview, status: testStatus(sec, sec*1000)}})
		}
	}
	a.OnMessage(core.ErrorMsg{Server: 2, Err: "cannot connect: refused"})
	rows := a.Table().Rows
	if rows[0].Cells[5].Text != "1000" || !strings.HasPrefix(rows[2].Cells[14].Text, "DOWN") || len(rows[2].Cells) != 15 {
		t.Errorf("%+v", rows)
	}
	if h := overviewHeader(a.Servers)[0]; !strings.Contains(h, "2 up │ 1 down") {
		t.Error(h)
	}
	if keys(a, "DOWN", "ENTER"); a.Server != 1 || a.Mode != Queries {
		t.Error(a.Server, a.Mode)
	}
	if keys(a, "A", "w", "s", "t", "a", "g", "ENTER"); a.Server != 2 || a.Mode != Queries {
		t.Error(a.Server, a.Mode)
	}
	if keys(a, "w", "UP", "ESC"); a.Server != 2 || a.Input != nil {
		t.Error("picker ESC")
	}
	if keys(a, "n"); a.Server != 0 {
		t.Error(a.Server)
	}
}

func TestRestartResetsRates(t *testing.T) {
	a := newApp("db1")
	restarted := testStatus(2, 5)
	restarted.Set("start_time", 1.65e9)
	for _, s := range []*grid.Doc{testStatus(1, 0), restarted} {
		a.OnMessage(core.SnapshotMsg{Snap: &Snapshot{mode: Status, status: s}})
	}
	if n := len(a.Table().Rows); n != 0 {
		t.Error("rates computed across a restart:", n)
	}
}

func TestEveryModeWithoutData(t *testing.T) {
	a := newApp("db1")
	for _, m := range Spec.Modes {
		a.Mode = m.Key
		for _, size := range [][2]int{{200, 30}, {20, 5}, {1, 1}, {0, 0}} {
			buf := core.NewBuffer(size[0], size[1])
			core.Draw(a, buf, &core.UIState{})
			if size[0] == 200 && !strings.Contains(buf.Text(), m.Title) {
				t.Error(m.Title)
			}
		}
	}
}
