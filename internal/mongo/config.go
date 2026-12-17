package mongo

import (
	"cmp"
	"fmt"
	"regexp"
	"strings"

	"dbtop/internal/core"
)

// 서버 목록 설정 파일(~/.mongodbtop.ini)과 접속 대상·인증 정보 결정.
//
// 비밀번호는 설정 파일에서 읽지 않는다 (uri 값에는 쓸 수 있다). 찾는 순서:
// -p > URI > password_env로 지정한 환경변수 > MONGODBTOP_PASSWORD_<NAME> > [defaults] password_env
// > MONGODB_PASSWORD > OS 키체인 > 터미널에서 입력

const passwordPrefix = "MONGODBTOP_PASSWORD_"

// own은 [defaults]와 [server:…]에 모두 쓸 수 있는 MongoDB 전용 값이다 (direct는 서버에만).
type own struct {
	authDB string
	direct *bool
}

type config = core.Config[own]

var configFormat = &core.ConfigFormat[own]{
	Spec: Spec, Env: "MONGODBTOP_CONFIG", File: "~/.mongodbtop.ini",
	Keys:          []string{"auth_db"},
	ServerKeys:    []string{"direct"},
	PasswordHint:  "password_env, " + passwordPrefix + "<NAME>, MONGODB_PASSWORD, keyring or the prompt",
	AddrKey:       "uri",
	ServerExample: "mongodb://host:27017",
	InlineComment: ";#",
	ExpandWord:    "members",
	Parse: func(s core.Section) (o own, err error) {
		o.authDB = s.Keys["auth_db"]
		o.direct, err = s.OptBool("direct")
		return o, err
	},
	CheckServer: func(addr string) error {
		if !strings.HasPrefix(addr, "mongodb://") && !strings.HasPrefix(addr, srvPrefix) {
			return fmt.Errorf("uri must start with mongodb:// or mongodb+srv://")
		}
		return nil
	},
}

func loadConfig(path string) (*config, error) { return configFormat.Load(path) }

// describe는 --list 출력이다.
func describe(c *config) string {
	return c.Describe("", func(uri string) string { u, _ := uriUser(uri); return u }, maskURI)
}

var userRe = regexp.MustCompile(`^mongodb(?:\+srv)?://([^@/?]*)@`)

// uriUser는 URI에 적힌 사용자 이름과 비밀번호 포함 여부다.
func uriUser(uri string) (user string, hasPassword bool) {
	m := userRe.FindStringSubmatch(uri)
	if m == nil {
		return "", false
	}
	u, _, hasPassword := strings.Cut(m[1], ":")
	return core.Unquote(u), hasPassword
}

// --- 접속 대상 결정 ---

type target struct {
	label  string
	opts   ConnectOpts
	expand bool
}

// cliAuth는 명령행에서 준 값이다. 설정과 URI보다 우선한다.
type cliAuth struct {
	user, authDB     string
	password         *string
	noDirect, expand bool
}

var mechanismRe = regexp.MustCompile(`(?i)[?&]authMechanism=([^&]*)`)

func makeTarget(p core.Picked[own], cfg *config, cli cliAuth, pw *core.PasswordSource) target {
	uriName, uriHasPw := uriUser(p.Addr)
	user := cmp.Or(cli.user, uriName, cfg.UserFor(p.Def))
	var def own
	key := maskURI(p.Addr)
	if p.Def != nil {
		def, key = p.Def.Own, p.Def.Name
	}
	mechanism := ""
	if m := mechanismRe.FindStringSubmatch(p.Addr); m != nil {
		mechanism = core.Unquote(m[1])
	}
	password := cli.password
	if password == nil && user != "" && !(uriHasPw && user == uriName) && needsPassword(mechanism) {
		if password = pw.Find(key, user, append(cfg.PasswordEnvs(passwordPrefix, p.Def), "MONGODB_PASSWORD")); password == nil {
			password = pw.Ask(key, user)
		}
	}
	o := ConnectOpts{URI: p.Addr, Password: core.Deref(password), HasPassword: password != nil && user != "",
		AuthDB: cmp.Or(cli.authDB, def.authDB, cfg.Own.authDB), NoDirect: cli.noDirect || def.direct != nil && !*def.direct}
	if user != uriName {
		o.User = user
	}
	return target{p.Label, o, cli.expand || cfg.ExpandFor(p.Def)}
}

// resolve는 CLI 인자(서버 이름 · 그룹 이름 · URI)와 -g 그룹을 접속 대상 목록으로 바꾼다.
func resolve(names, groups []string, cfg *config, cli cliAuth, pw *core.PasswordSource) ([]target, error) {
	label := func(addr string) (string, error) {
		if !strings.Contains(addr, "://") {
			return "", fmt.Errorf("unknown server or group '%s' (use a mongodb:// URI or a name from the config file; see --list)", addr)
		}
		return uriHosts(addr)
	}
	picked, err := cfg.Pick(names, groups, label)
	if err == nil && picked == nil {
		picked, err = cfg.Pick([]string{cmp.Or(pw.Getenv("MONGODB_URI"), "mongodb://localhost:27017")}, nil, label)
	}
	if err != nil {
		return nil, err
	}
	var out []target
	for _, p := range picked {
		if _, err := uriHosts(p.Addr); err != nil { // 설정 파일의 URI도 접속하기 전에 검사한다
			return nil, err
		}
		out = append(out, makeTarget(p, cfg, cli, pw))
	}
	return out, nil
}
