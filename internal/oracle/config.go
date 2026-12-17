package oracle

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"dbtop/internal/core"
)

// 서버 목록 설정 파일(~/.oracletop.ini)과 접속 대상·인증 정보 결정.
//
// 접속 대상 문법 (CLI 인자와 설정 파일의 server 값):
//
//	[user@]host[:port]/service
//	[user@]host:port:SID
//	oracle://[user[:password]@]host[:port]/service[?옵션=값&...]
//
// 비밀번호는 설정 파일에서 읽지 않는다. 찾는 순서:
// -P > password_env로 지정한 환경변수 > ORACLETOP_PASSWORD_<NAME> > [defaults] password_env
// > ORACLE_PASSWORD > OS 키체인 > 터미널에서 입력

const passwordPrefix = "ORACLETOP_PASSWORD_"

var roles = []string{"sysasm", "sysbackup", "sysdba", "sysdg", "syskm", "sysoper", "sysrac"}

func parseRole(v string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(v))
	if s != "" && !slices.Contains(roles, s) {
		return "", fmt.Errorf("role must be one of %s", strings.Join(roles, ", "))
	}
	return s, nil
}

// optionNames는 options에 쓸 수 있는 go-ora의 접속 옵션이다. 나머지(파일에 추적 기록, 제한 시간 등)는 받지 않는다.
var optionNames = []string{"AUTH SERV", "AUTH TYPE", "DATA INTEGRITY", "ENCRYPTION", "PROXY CLIENT NAME", "SERVER", "SSL", "SSL VERIFY",
	"UNIX SOCKET", "WALLET", "WALLET PASSWORD"}

// secretOptions는 값이 비밀번호인 옵션이다. 설정 파일에는 쓸 수 없다.
var secretOptions = []string{"WALLET PASSWORD"}

// parseOptions는 "키=값;키=값" (URI에서는 &)을 읽는다.
func parseOptions(pairs [][2]string) ([][2]string, error) {
	var out [][2]string
	for _, kv := range pairs {
		k := strings.ToUpper(strings.Join(strings.FieldsFunc(kv[0], func(r rune) bool { return r == ' ' || r == '_' }), " "))
		if !slices.Contains(optionNames, k) {
			return nil, fmt.Errorf("option %s is not supported (use %s)", strings.TrimSpace(kv[0]), strings.Join(optionNames, ", "))
		}
		out = append(out, [2]string{k, strings.TrimSpace(kv[1])})
	}
	return out, nil
}

func splitOptions(s string) ([][2]string, error) {
	var pairs [][2]string
	for _, p := range strings.Split(s, ";") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		k, v, ok := strings.Cut(p, "=")
		if !ok {
			return nil, fmt.Errorf("cannot parse options near '%s' (use KEY=VALUE;KEY2=VALUE2)", k)
		}
		pairs = append(pairs, [2]string{k, v})
	}
	return parseOptions(pairs)
}

func hasSecret(opts [][2]string) bool {
	return slices.ContainsFunc(opts, func(kv [2]string) bool { return slices.Contains(secretOptions, kv[0]) })
}

// --- 접속 대상 문법 ---

// address는 접속 대상 문자열을 해석한 결과다.
type address struct {
	host, service, sid, user, role string
	port                           int
	password                       *string
	options                        [][2]string
}

var (
	uriRe      = regexp.MustCompile(`(?i)^oracle://(.*)$`)
	maskUserRe = regexp.MustCompile(`(?i)(oracle://[^:@/]*):\S*@`)
	maskOptRe  = regexp.MustCompile(`(?i)([?&]wallet(?:[ +_]|%20)password=)[^&]*`)
	hostRe     = regexp.MustCompile(`^(\[[0-9A-Fa-f:.%]+\]|[^\[\]:/\s?#@]+)(?::(\d+))?(?::([^:/]+))?$`)
)

// setHost는 host[:port[:SID]]를 읽는다.
func (a *address) setHost(s string) error {
	m := hostRe.FindStringSubmatch(s)
	if m == nil || m[3] != "" && m[2] == "" {
		return fmt.Errorf("invalid server address %s (use host[:port]/service)", s)
	}
	a.host, a.sid, a.port = strings.Trim(m[1], "[]"), m[3], defaultPort
	if m[2] != "" {
		p, err := strconv.Atoi(m[2])
		if err != nil || p < 1 || p > 65535 {
			return fmt.Errorf("invalid port %s", m[2])
		}
		a.port = p
	}
	return nil
}

func parseAddress(spec string) (address, error) {
	var a address
	spec = strings.TrimSpace(spec)
	m := uriRe.FindStringSubmatch(spec)
	if m == nil {
		if at := strings.LastIndex(spec, "@"); at >= 0 {
			a.user, spec = spec[:at], spec[at+1:]
		}
		if strings.Contains(a.user, "/") { // sqlplus의 user/password@ 형식: 비밀번호를 오류에 남기지 않는다
			return address{}, fmt.Errorf("user/password@host is not supported (leave the password out, or use oracle://user:password@host/service)")
		}
		hostPort, service, _ := strings.Cut(strings.TrimPrefix(spec, "//"), "/")
		if hostPort == "" {
			return a, fmt.Errorf("empty server address")
		}
		a.service = service
		return a, a.setHost(hostPort)
	}

	rest, query, _ := strings.Cut(m[1], "?")
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		u, pw, hasPw := strings.Cut(rest[:at], ":")
		a.user, rest = core.Unquote(u), rest[at+1:]
		if hasPw {
			pw = core.Unquote(pw)
			a.password = &pw
		}
	}
	hostPort, service, _ := strings.Cut(rest, "/")
	if hostPort == "" {
		return a, fmt.Errorf("missing host in %s", maskAddress(spec))
	}
	a.service = core.Unquote(service)
	if err := a.setHost(hostPort); err != nil {
		return a, err
	}
	var extra [][2]string
	for _, kv := range core.ParseQuery(query) {
		var err error
		switch strings.ToLower(kv[0]) {
		case "role", "dba privilege", "dba_privilege":
			a.role, err = parseRole(kv[1])
		case "sid":
			a.sid = kv[1]
		case "service", "service name", "service_name":
			a.service = kv[1]
		default:
			extra = append(extra, kv)
		}
		if err != nil {
			return a, err
		}
	}
	var err error
	a.options, err = parseOptions(extra)
	return a, err
}

// label은 설정에 없는 주소의 표시 이름이다.
func (a address) label() string {
	s := a.host
	if strings.Contains(s, ":") {
		s = "[" + s + "]"
	}
	if a.port != defaultPort {
		s += ":" + strconv.Itoa(a.port)
	}
	if name := cmp.Or(a.service, a.sid); name != "" {
		s += "/" + name
	}
	return s
}

// maskAddress는 화면에 비밀번호가 찍히지 않도록 가린다.
func maskAddress(spec string) string {
	return maskOptRe.ReplaceAllString(maskUserRe.ReplaceAllString(spec, "$1:***@"), "$1***")
}

// --- 설정 파일 ---

// own은 [defaults]와 [server:…]에 모두 쓸 수 있는 Oracle 전용 값이다.
type own struct {
	service, role string
	options       [][2]string
}

type config = core.Config[own]

var configFormat = &core.ConfigFormat[own]{
	Spec: Spec, Env: "ORACLETOP_CONFIG", File: "~/.oracletop.ini",
	Keys:          []string{"service", "role", "options"},
	PasswordHint:  "password_env, " + passwordPrefix + "<NAME>, ORACLE_PASSWORD, keyring or the prompt",
	ServerExample: "host[:port]/service",
	ExpandWord:    "instances",
	Parse: func(s core.Section) (o own, err error) {
		o.service = s.Keys["service"]
		// 공백 뒤의 ;는 줄 끝 주석이므로 URI처럼 &로 나눠도 되게 한다.
		if o.options, err = splitOptions(strings.ReplaceAll(s.Keys["options"], "&", ";")); err != nil {
			return o, err
		}
		if hasSecret(o.options) {
			return o, fmt.Errorf("passwords are not read from the config file (use a cwallet.sso auto-login wallet)")
		}
		o.role, err = parseRole(s.Keys["role"])
		return o, err
	},
	CheckServer: func(addr string) error {
		a, err := parseAddress(addr)
		if err == nil && (a.password != nil || hasSecret(a.options)) {
			err = fmt.Errorf("passwords are not read from the config file")
		}
		return err
	},
}

func loadConfig(path string) (*config, error) { return configFormat.Load(path) }

// describe는 --list 출력이다.
func describe(c *config) string {
	return c.Describe("", func(addr string) string { a, _ := parseAddress(addr); return a.user }, maskAddress)
}

// --- 접속 대상 결정 ---

type target struct {
	label  string
	opts   ConnectOpts
	expand bool
}

// cliAuth는 명령행에서 준 값이다. 설정과 주소보다 우선한다.
type cliAuth struct {
	user, service, role string
	password            *string
	expand              bool
}

// needsPassword는 OS 인증이나 월렛(클라이언트 인증서)을 쓰지 않는 접속인지.
func needsPassword(o ConnectOpts) bool {
	return !slices.ContainsFunc(o.Options, func(kv [2]string) bool {
		return kv[0] == "WALLET" || kv[0] == "AUTH TYPE" && !strings.EqualFold(kv[1], "normal")
	})
}

func makeTarget(p core.Picked[own], cfg *config, cli cliAuth, pw *core.PasswordSource) (target, error) {
	a, err := parseAddress(p.Addr)
	if err != nil {
		return target{}, err
	}
	var def own
	key := a.label()
	if p.Def != nil {
		def, key = p.Def.Own, p.Def.Name
	}
	o := ConnectOpts{
		Host: a.host, Port: a.port, SID: a.sid, Service: cmp.Or(cli.service, a.service),
		User: cmp.Or(cli.user, a.user, cfg.UserFor(p.Def)), Password: cli.password,
		Role:    cmp.Or(cli.role, a.role, def.role, cfg.Own.role),
		Options: slices.Concat(cfg.Own.options, def.options, a.options),
	}
	if cli.service != "" {
		o.SID = ""
	}
	if o.Service == "" && o.SID == "" {
		o.Service = cmp.Or(def.service, cfg.Own.service)
	}
	if o.Service == "" && o.SID == "" {
		return target{}, fmt.Errorf("%s: a service name is required (host[:port]/service, or --service)", key)
	}
	if o.User == "" && needsPassword(o) {
		return target{}, fmt.Errorf("%s: a user name is required (user@%s, or --user)", key, a.label())
	}
	if o.Password == nil && o.User == a.user {
		o.Password = a.password
	}
	if o.Password == nil && needsPassword(o) {
		if o.Password = pw.Find(key, o.User, append(cfg.PasswordEnvs(passwordPrefix, p.Def), "ORACLE_PASSWORD")); o.Password == nil {
			// 빈 비밀번호로 먼저 시도하면 로그인 실패로 기록되고 계정이 잠길 수 있으므로 미리 묻는다
			o.Password = pw.Ask(key, o.User)
		}
		if core.Deref(o.Password) == "" {
			return target{}, fmt.Errorf("%s: no password for %s (set ORACLE_PASSWORD, or run in a terminal to be asked)", key, o.User)
		}
	}
	return target{p.Label, o, cli.expand || cfg.ExpandFor(p.Def)}, checkURL(o)
}

// resolve는 CLI 인자와 -g 그룹을 접속 대상 목록으로 바꾼다.
func resolve(names, groups []string, cfg *config, cli cliAuth, pw *core.PasswordSource) ([]target, error) {
	label := func(addr string) (string, error) { a, err := parseAddress(addr); return a.label(), err }
	picked, err := cfg.Pick(names, groups, label)
	if err == nil && picked == nil {
		seed := pw.Getenv("ORACLE_SERVER")
		if seed == "" {
			return nil, fmt.Errorf("no server given (use host[:port]/service, ORACLE_SERVER, or default = … in the config file)")
		}
		picked, err = cfg.Pick([]string{seed}, nil, label)
	}
	if err != nil {
		return nil, err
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
