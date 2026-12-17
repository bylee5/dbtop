package pg

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"dbtop/internal/core"
)

// 서버 목록 설정 파일(~/.postgresqltop.ini)과 접속 대상·인증 정보 결정.
//
// 접속 대상 문법 (CLI 인자와 설정 파일의 server 값):
//
//	[user@]host[:port][/dbname]
//	/unix/socket/dir[:port]
//	postgresql://[user[:password]@][host][:port][/dbname][?libpq키=값&...]
//
// 비밀번호는 설정 파일에서 읽지 않는다. 찾는 순서:
// -P > password_env로 지정한 환경변수 > POSTGRESQLTOP_PASSWORD_<NAME> > [defaults] password_env
// > OS 키체인 > PGPASSWORD, ~/.pgpass > 서버가 요구하면 터미널에서 입력

const (
	configEnv      = "POSTGRESQLTOP_CONFIG"
	passwordPrefix = "POSTGRESQLTOP_PASSWORD_"
)

var sslModes = []string{"disable", "allow", "prefer", "require", "verify-ca", "verify-full"}

func parseSSLMode(v string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(v))
	if s != "" && !slices.Contains(sslModes, s) {
		return "", fmt.Errorf("sslmode must be one of %s", strings.Join(sslModes, ", "))
	}
	return s, nil
}

var (
	paramRe  = regexp.MustCompile(`(\w+)\s*=\s*('(?:[^'\\]|\\.)*'|[^\s;]*)`)
	escapeRe = regexp.MustCompile(`\\(.)`)
)

// parseParams는 libpq 키워드 목록 "key=value key2='a b'"를 읽는다. 비밀번호는 받지 않는다.
func parseParams(v string) (map[string]string, error) {
	out := map[string]string{}
	for _, m := range paramRe.FindAllStringSubmatch(v, -1) {
		k, val := strings.ToLower(m[1]), m[2]
		if len(val) >= 2 && val[0] == '\'' {
			val = escapeRe.ReplaceAllString(val[1:len(val)-1], "$1")
		}
		if k == "password" {
			return nil, fmt.Errorf("params must not contain password")
		}
		out[k] = val
	}
	rest := strings.TrimSpace(strings.ReplaceAll(paramRe.ReplaceAllString(v, ""), ";", ""))
	if rest != "" {
		return nil, fmt.Errorf("cannot parse params near '%s' (use key=value key2=value2)", rest)
	}
	return out, nil
}

// --- 접속 대상 문법 ---

// address는 접속 대상 문자열을 해석한 결과다. 빈 값은 libpq 기본값.
type address struct {
	host, port, user, dbname, sslmode string
	password                          *string
	params                            map[string]string
}

func joinLabel(host, port string) string {
	host = cmp.Or(host, "localhost")
	if port != "" {
		return host + ":" + port
	}
	return host
}

func (a *address) label(getenv func(string) string) string {
	return joinLabel(cmp.Or(a.host, getenv("PGHOST")), a.port)
}

var (
	ipv6Re   = regexp.MustCompile(`^\[([^\]]+)\](?::(\d+))?$`)
	digitsRe = regexp.MustCompile(`^\d+$`)
	socketRe = regexp.MustCompile(`^(.*?)(?::(\d+))?$`)
	uriRe    = regexp.MustCompile(`(?i)^postgres(?:ql)?://(.*)$`)
)

// parseHostPort: host:port, [IPv6]:port, IPv6, h1:p1,h2:p2 (다중 호스트).
func parseHostPort(hp string) (host, port string, err error) {
	if strings.Contains(hp, ",") { // 각 호스트의 포트를 같은 순서로 넘긴다
		var hosts, ports []string
		for _, part := range strings.Split(hp, ",") {
			h, p, err := parseHostPort(part)
			if err != nil {
				return "", "", err
			}
			hosts, ports = append(hosts, h), append(ports, p)
		}
		if port = strings.Join(ports, ","); strings.Trim(port, ",") == "" {
			port = ""
		}
		return strings.Join(hosts, ","), port, nil
	}
	if strings.HasPrefix(hp, "[") {
		m := ipv6Re.FindStringSubmatch(hp)
		if m == nil {
			return "", "", fmt.Errorf("invalid address '%s'", hp)
		}
		return m[1], m[2], nil
	}
	if strings.Count(hp, ":") == 1 {
		h, p, _ := strings.Cut(hp, ":")
		if !digitsRe.MatchString(p) {
			return "", "", fmt.Errorf("invalid port in '%s'", hp)
		}
		return h, p, nil
	}
	return hp, "", nil // 호스트만, 또는 대괄호 없는 IPv6
}

func parseAddress(spec string) (address, error) {
	var a address
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return a, nil
	}
	var err error
	m := uriRe.FindStringSubmatch(spec)
	if m == nil {
		if at := strings.LastIndex(spec, "@"); at >= 0 && !strings.Contains(spec[:at], "/") {
			a.user, spec = spec[:at], spec[at+1:]
		}
		if spec == "" {
			return a, fmt.Errorf("empty server address")
		}
		if spec[0] == '/' { // 유닉스 소켓 디렉터리 (포트는 소켓 파일 이름을 정한다)
			mm := socketRe.FindStringSubmatch(spec)
			a.host, a.port = mm[1], mm[2]
			return a, nil
		}
		hp, db, _ := strings.Cut(spec, "/")
		a.dbname = db
		if a.host, a.port, err = parseHostPort(hp); err == nil && a.host == "" {
			err = fmt.Errorf("missing host in '%s'", spec)
		}
		return a, err
	}

	rest, query, _ := strings.Cut(m[1], "?")
	netloc, db, _ := strings.Cut(rest, "/")
	a.dbname = core.Unquote(db)
	hostport := netloc
	if at := strings.LastIndex(netloc, "@"); at >= 0 {
		hostport = netloc[at+1:]
		u, pw, hasPw := strings.Cut(netloc[:at], ":")
		a.user = core.Unquote(u)
		if hasPw {
			pw = core.Unquote(pw)
			a.password = &pw
		}
	}
	if a.host, a.port, err = parseHostPort(core.Unquote(hostport)); err != nil {
		return a, err
	}
	a.params = map[string]string{}
	for _, kv := range core.ParseQuery(query) {
		k, v := strings.ToLower(kv[0]), kv[1]
		switch k {
		case "sslmode":
			if a.sslmode, err = parseSSLMode(v); err != nil {
				return a, err
			}
		case "dbname":
			a.dbname = v
		case "host":
			a.host = v
		case "port":
			a.port = v
		case "user":
			a.user = v
		case "password":
			a.password = &v
		default:
			a.params[k] = v
		}
	}
	return a, nil
}

var (
	maskUserRe  = regexp.MustCompile(`(?i)(postgres(?:ql)?://[^:@/]*):[^@/]*@`)
	maskParamRe = regexp.MustCompile(`(?i)([?&]password=)[^&]*`)
)

// maskAddress는 화면에 비밀번호가 찍히지 않도록 URI의 인증 정보를 가린다.
func maskAddress(spec string) string {
	return maskParamRe.ReplaceAllString(maskUserRe.ReplaceAllString(spec, "$1:***@"), "$1***")
}

// --- 설정 파일 ---

// own은 [defaults]와 [server:…]에 모두 쓸 수 있는 PostgreSQL 전용 값이다.
type own struct {
	dbname  string
	sslmode string
	params  map[string]string
}

type (
	config    = core.Config[own]
	serverDef = core.ServerDef[own]
)

var configFormat = &core.ConfigFormat[own]{
	Spec: Spec, Env: configEnv, File: "~/.postgresqltop.ini",
	Keys:          []string{"dbname", "sslmode", "params"},
	PasswordHint:  "password_env, " + passwordPrefix + "<NAME>, PGPASSWORD, ~/.pgpass, keyring or the prompt",
	ServerExample: "host, host:port or postgresql://...",
	Parse: func(s core.Section) (o own, err error) {
		o.dbname = s.Keys["dbname"]
		if o.sslmode, err = parseSSLMode(s.Keys["sslmode"]); err == nil {
			o.params, err = parseParams(s.Keys["params"])
		}
		return o, err
	},
	CheckServer: func(addr string) error {
		a, err := parseAddress(addr)
		if err == nil && a.password != nil {
			err = fmt.Errorf("passwords are not read from the config file")
		}
		return err
	},
}

func loadConfig(path string) (*config, error) { return configFormat.Load(path) }

// describe는 --list 출력이다.
func describe(c *config) string {
	return c.Describe("(default)", func(addr string) string { a, _ := parseAddress(addr); return a.user }, maskAddress)
}

// --- 접속 대상 결정 ---

type target struct {
	label  string
	opts   ConnectOpts
	expand bool
	key    string // 비밀번호를 물을 때 보여 줄 이름 (설정의 서버 이름 또는 주소)
}

// cliAuth는 명령행에서 준 값이다. 설정과 주소보다 우선한다.
type cliAuth struct {
	user, dbname, port, sslmode string
	password                    *string
	expand                      bool
}

func defaultUser() string {
	if u := os.Getenv("PGUSER"); u != "" {
		return u
	}
	return cmp.Or(core.OSUser(), "?")
}

func makeTarget(p core.Picked[own], cfg *config, cli cliAuth, pw *core.PasswordSource) (target, error) {
	a, err := parseAddress(p.Addr)
	if err != nil {
		return target{}, err
	}
	var def own
	key := a.label(pw.Getenv)
	if p.Def != nil {
		def, key = p.Def.Own, p.Def.Name
	}
	user := cmp.Or(cli.user, a.user, cfg.UserFor(p.Def))
	password := cli.password
	if password == nil && (user == a.user || a.user == "") {
		password = a.password
	}
	if password == nil {
		password = pw.Find(key, user, cfg.PasswordEnvs(passwordPrefix, p.Def))
	}
	params := map[string]string{}
	for _, m := range []map[string]string{cfg.Own.params, def.params, a.params} {
		maps.Copy(params, m)
	}
	return target{p.Label, ConnectOpts{
		Host: a.host, Port: cmp.Or(cli.port, a.port), User: user, Password: password,
		DBName:  cmp.Or(cli.dbname, a.dbname, def.dbname, cfg.Own.dbname),
		SSLMode: cmp.Or(cli.sslmode, a.sslmode, def.sslmode, cfg.Own.sslmode),
		Params:  params,
	}, cli.expand || cfg.ExpandFor(p.Def), key}, nil
}

// resolve는 CLI 인자와 -g 그룹을 접속 대상 목록으로 바꾼다.
func resolve(names, groups []string, cfg *config, cli cliAuth, pw *core.PasswordSource) ([]target, error) {
	picked, err := cfg.Pick(names, groups, func(addr string) (string, error) {
		a, err := parseAddress(addr)
		return a.label(pw.Getenv), err
	})
	if err != nil {
		return nil, err
	}
	if picked == nil { // psql처럼 libpq 기본값(PGHOST, PGPORT, 유닉스 소켓)으로 접속한다
		picked = []core.Picked[own]{{Label: joinLabel(pw.Getenv("PGHOST"), pw.Getenv("PGPORT"))}}
	}
	var out []target
	for _, p := range picked {
		t, err := makeTarget(p, cfg, cli, pw)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}
