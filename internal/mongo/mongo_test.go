package mongo

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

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
			if asked == nil {
				return "", fmt.Errorf("must not prompt")
			}
			*asked++
			return "typed", nil
		}, DefaultUser: func() string { return "" }}
}

const testINI = `
[defaults]
interval = 5
user = monitor
auth_db = admin
default = stage

[server:prod-rs]
uri = mongodb://db1:27017,db2:27017/?replicaSet=rs0   ; 주석
groups = prod
expand = members  # 주석

[server:prod-analytics]
uri = mongodb://db9:27017
groups = prod, analytics
password_env = ANALYTICS_PW
direct = no

[server:stage]
uri = mongodb://admin:inline@stage-db:27017
`

func TestConfigResolve(t *testing.T) {
	cfg, err := loadConfig(writeFile(t, testINI))
	if err != nil {
		t.Fatal(err)
	}
	if l := describe(cfg); cfg.Interval != 5 || strings.Contains(l, "inline") || !strings.Contains(l, "***@stage-db") || !strings.Contains(l, "URI") {
		t.Errorf("%+v\n%s", cfg, l)
	}
	get := func(cfg *config, names, groups []string, cli cliAuth, env map[string]string, asked *int, want string) {
		t.Helper()
		ts, err := resolve(names, groups, cfg, cli, passwords(env, asked))
		var got []string
		for _, x := range ts {
			o := x.opts
			got = append(got, fmt.Sprintf("%s=%s %s/%s@%s%s%s", x.label, o.URI, o.User, o.Password, o.AuthDB, grid.When(o.NoDirect, " nodirect"),
				grid.When(x.expand, " expand")))
		}
		if err != nil || strings.Join(got, "; ") != want {
			t.Errorf("%v:\n got %s\nwant %s (%v)", names, strings.Join(got, "; "), want, err)
		}
	}
	rs, an := "prod-rs=mongodb://db1:27017,db2:27017/?replicaSet=rs0 monitor/", "prod-analytics=mongodb://db9:27017 monitor/"
	get(cfg, nil, []string{"prod"}, cliAuth{}, map[string]string{"MONGODBTOP_PASSWORD_PROD_RS": "rs", "ANALYTICS_PW": "an", "MONGODB_PASSWORD": "g"}, nil,
		rs+"rs@admin expand; "+an+"an@admin nodirect")
	get(cfg, []string{"@analytics", "prod-analytics", "mongodb://x"}, nil, cliAuth{}, map[string]string{"MONGODB_PASSWORD": "g"}, nil,
		an+"g@admin nodirect; x:27017=mongodb://x monitor/g@admin")
	// URI에 비밀번호가 있으면 찾지도 묻지도 않는다
	get(cfg, nil, nil, cliAuth{}, map[string]string{"MONGODB_PASSWORD": "g"}, nil, "stage=mongodb://admin:inline@stage-db:27017 /@admin")
	asked := 0
	get(cfg, nil, []string{"prod"}, cliAuth{}, nil, &asked, rs+"typed@admin expand; "+an+"typed@admin nodirect")
	if asked != 1 {
		t.Error("asked", asked)
	}
	pw := "pw"
	get(cfg, []string{"stage"}, nil, cliAuth{user: "root", password: &pw, authDB: "other", noDirect: true, expand: true}, nil, nil,
		"stage=mongodb://admin:inline@stage-db:27017 root/pw@other nodirect expand")
	get(cfg, []string{"stage"}, nil, cliAuth{password: &pw}, nil, nil, "stage=mongodb://admin:inline@stage-db:27017 /pw@admin")

	none := &config{}
	get(none, nil, nil, cliAuth{}, nil, nil, "localhost:27017=mongodb://localhost:27017 /@")
	get(none, nil, nil, cliAuth{}, map[string]string{"MONGODB_URI": "mongodb://a%40b@E:1", "MONGODB_PASSWORD": "p"}, nil, "e:1=mongodb://a%40b@E:1 /p@")
	get(none, []string{"mongodb://u@h/?authMechanism=MONGODB-X509&tls=true"}, nil, cliAuth{}, nil, nil, "h:27017=mongodb://u@h/?authMechanism=MONGODB-X509&tls=true /@")
	get(none, []string{"mongodb+srv://u:p@c.example.net/?x=1"}, nil, cliAuth{}, nil, nil, "c.example.net=mongodb+srv://u:p@c.example.net/?x=1 /@")
	for _, bad := range []string{"nope", "@nope", "host:27017", "http://h", "mongodb://", "mongodb://u:secret@h:x", "mongodb://u:sec/ret@h", "mongodb+srv://u:secret@"} {
		if _, err := resolve([]string{bad}, nil, cfg, cliAuth{}, passwords(map[string]string{"MONGODB_PASSWORD": "g"}, nil)); err == nil ||
			strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "ret@") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestConfigErrors(t *testing.T) {
	for body, want := range map[string]string{
		"[server:x]\nuri = mongodb://h\npassword = secret\n": "password",
		"[server:x]\nuri = mongodb://h\nusr = typo\n":        "usr",
		"[server:x]\nuri = http://h\n":                       "mongodb://",
		"[server:x]\ngroups = a\n":                           "'uri' is required",
		"[server:x]\nuri = mongodb://h\ndirect = maybe\n":    "direct",
		"[defaults]\ndirect = no\n":                          "direct",
		"[whatever]\n":                                       "whatever",
		"[defaults]\nmode = Z\n":                             "mode",
	} {
		if _, err := loadConfig(writeFile(t, body)); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: %v", body, err)
		}
	}
	cfg, err := loadConfig("../../packaging/ini/mongodbtop.ini.example")
	if err != nil {
		t.Fatal(err)
	}
	if got := len(cfg.Servers); got != 3 {
		t.Error("example servers", got)
	}
}

func TestMemberURI(t *testing.T) {
	tls := [2]string{"tls", "true"}
	for _, c := range []struct {
		uri, host string
		extra     [][2]string
		want      string
	}{
		{"mongodb://u:p%40ss@db1:27017,db2:27017/admin?replicaSet=rs0&tls=true&directConnection=false", "db2:27017", nil, "mongodb://u:p%40ss@db2:27017/admin?tls=true"},
		{"mongodb://a:1/?replicaSet=x", "b:2", nil, "mongodb://b:2/"},
		{"mongodb+srv://c.example.net/?retryWrites=true&srvMaxHosts=2", "n1:27017", [][2]string{tls}, "mongodb://n1:27017/?retryWrites=true&tls=true"},
		{"mongodb+srv://c.example.net", "n1:27017", [][2]string{tls}, "mongodb://n1:27017/?tls=true"},
		{"mongodb://h?tls=false", "n:1", [][2]string{tls}, "mongodb://n:1/?tls=false"},
	} {
		if got, err := memberURI(c.uri, c.host, c.extra...); err != nil || got != c.want {
			t.Errorf("%s: %s %v", c.uri, got, err)
		}
	}
}

func TestClientOptions(t *testing.T) {
	for _, c := range []struct {
		o    ConnectOpts
		want string // direct 서버선택시간 접속시간 사용자/비밀번호@인증DB
	}{
		{ConnectOpts{URI: "mongodb://h"}, "true 5s 5s -"},
		{ConnectOpts{URI: "mongodb://h", NoDirect: true}, "- 5s 5s -"},
		{ConnectOpts{URI: "mongodb://h/?directConnection=false"}, "false 5s 5s -"},
		{ConnectOpts{URI: "mongodb://h/?replicaSet=r&serverSelectionTimeoutMS=100&connectTimeoutMS=200"}, "- 100ms 200ms -"},
		{ConnectOpts{URI: "mongodb://h,i"}, "- 5s 5s -"},
		{ConnectOpts{URI: "mongodb://u:p@h/shop"}, "true 5s 5s u/p@shop"},
		{ConnectOpts{URI: "mongodb://u:p@h/shop?authSource=x", AuthDB: "y"}, "true 5s 5s u/p@y"},
		{ConnectOpts{URI: "mongodb://u:p@h", User: "v", Password: "q", HasPassword: true}, "true 5s 5s v/q@admin"},
		{ConnectOpts{URI: "mongodb://h/shop?authSource=x", User: "v", Password: "q", HasPassword: true}, "true 5s 5s v/q@x"},
		{ConnectOpts{URI: "mongodb://h", AuthDB: "y"}, "true 5s 5s -"},
	} {
		o, err := clientOptions(c.o)
		if err != nil {
			t.Errorf("%+v: %v", c.o, err)
			continue
		}
		direct, auth := "-", "-"
		if o.Direct != nil {
			direct = fmt.Sprint(*o.Direct)
		}
		if a := o.Auth; a != nil {
			auth = a.Username + "/" + a.Password + "@" + a.AuthSource
		}
		if got := fmt.Sprintf("%s %v %v %s", direct, *o.ServerSelectionTimeout, *o.ConnectTimeout, auth); got != c.want || *o.AppName != AppName {
			t.Errorf("%+v: %s want %s", c.o, got, c.want)
		}
	}
	if _, err := clientOptions(ConnectOpts{URI: "mongodb://h", User: "v"}); err == nil || !strings.Contains(err.Error(), "password is required") {
		t.Error(err)
	}
}

func TestRatesNeedTwoSamples(t *testing.T) {
	at := func(ms int64) *grid.Doc { return grid.D("uptimeMillis", ms) }
	if newRates(at(1000), at(50000)) != nil || newRates(at(1000), nil) != nil || newRates(at(1000), at(1000)) != nil {
		t.Error("restart / first sample must give no rates")
	}
	if r := newRates(at(12000), at(10000)); r == nil || r.dt != 2 {
		t.Error(r)
	}
}

func TestKillKeys(t *testing.T) {
	app := core.NewApp(Spec, []string{"s"}, Transactions, 2, false)
	app.Cur().Apply(&Snapshot{mode: Transactions, status: grid.NewDoc(), hasOps: true, taken: time.Now(), ops: []Op{newOp(grid.D(
		"opid", int64(5), "lsid", grid.D("id", "abc"), "transaction", grid.D("parameters", grid.D("autocommit", false))))}})
	for mode, want := range map[byte]string{Transactions: "Kill session abc and abort its transaction? (y/N)", Queries: "Kill operation 5? (y/N)"} {
		app.Mode, app.ShowIdle = mode, true
		for _, key := range []string{"k", "x"} {
			app.HandleKey(key)
			p, ok := app.Input.(core.Prompt)
			if !ok || p.Label != want {
				t.Errorf("%c %s: %+v", mode, key, app.Input)
			}
			app.HandleKey("n")
		}
	}
	app.HandleKey("e")
	if d, ok := app.Input.(core.Detail); !ok || d.Title != "opid: 5" || !strings.Contains(d.Text, "\n  \"opid\": 5,\n") {
		t.Errorf("%+v", app.Input)
	}
}

func TestEveryModeWithoutData(t *testing.T) {
	app := core.NewApp(Spec, []string{"s"}, Queries, 2, false)
	for _, st := range []*grid.Doc{nil, grid.NewDoc()} {
		if st != nil {
			app.Cur().Apply(&Snapshot{mode: Status, status: st, taken: time.Now()})
		}
		for _, m := range Spec.Modes {
			app.Mode = m.Key
			buf := core.NewBuffer(100, 20)
			core.Draw(app, buf, &core.UIState{})
			if cmp.Or(strings.TrimSpace(buf.Text()), "") == "" {
				t.Errorf("%c: empty screen", m.Key)
			}
		}
	}
}

func TestOptimeIsLocal(t *testing.T) {
	at := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	s := &server{repl: newReplStatus(grid.D("members", []any{grid.D("name", "a", "state", int64(1), "health", 1.0, "optimeDate", at)}))}
	if got := replTable(s).Rows[0].Cells[4].Text; got != at.Local().Format("01-02 15:04:05") {
		t.Error(got)
	}
}

func TestOpDetails(t *testing.T) {
	o := newOp(grid.D("command", grid.D("update", "c", "lsid", int64(1), "txnNumber", int64(9), "autocommit", false, "$db", "x", "ordered", true),
		"transaction", grid.D("parameters", grid.D("txnNumber", int64(9)))))
	if o.Command != `{"update":"c","ordered":true}` {
		t.Error("noisy fields:", o.Command)
	}
	if o.Txn != nil {
		t.Error("a retryable write is not a transaction")
	}
}

// 비활성 트랜잭션은 idle 세션으로 나타나므로 T 모드는 항상 idle 세션을 조회한다.
func TestCurrentOpPipeline(t *testing.T) {
	const tail = `],"cursor":{}}`
	for _, c := range []struct {
		mode byte
		idle bool
		want string
	}{
		{Queries, false, `"idleConnections":false,"idleSessions":false}}` + tail},
		{Queries, true, `"idleConnections":true,"idleSessions":true}}` + tail},
		{Transactions, false, `"idleConnections":false,"idleSessions":true}},{"$match":{"transaction.parameters.autocommit":false}}` + tail},
	} {
		key := `admin {"aggregate":1,"pipeline":[{"$currentOp":{"allUsers":true,` + c.want
		col := &Collector{run: &replay{t, map[string]goldenAnswer{key: {BSON: []byte{5, 0, 0, 0, 0}}}}}
		if _, err := col.currentOp(context.Background(), c.mode, c.idle); err != nil {
			t.Error(err)
		}
	}
}
