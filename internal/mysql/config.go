package mysql

import (
	"cmp"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"dbtop/internal/core"
)

// 서버 목록 설정 파일(~/.mysqltop.ini)과 접속 대상·인증 정보 결정.
//
// 접속 대상 문법 (CLI 인자와 설정 파일의 server 값):
//
//	[user@]host[:port]
//	[user@]/path/to/mysqld.sock
//	mysql://[user[:password]@]host[:port][/database][?ssl-mode=REQUIRED&ssl-ca=…&socket=…]
//
// 비밀번호는 설정 파일에서 읽지 않는다. 찾는 순서:
// -p > password_env로 지정한 환경변수 > MYSQLTOP_PASSWORD_<NAME> > [defaults] password_env > MYSQL_PWD
// > OS 키체인 > my.cnf의 [client] password (defaults_file, 없으면 ~/.my.cnf) > 터미널에서 입력

const passwordPrefix = "MYSQLTOP_PASSWORD_"

var sslModes = []string{"DISABLED", "PREFERRED", "REQUIRED", "VERIFY_CA", "VERIFY_IDENTITY"}

func parseSSLMode(v string) (string, error) {
	s := strings.ReplaceAll(strings.ToUpper(strings.TrimSpace(v)), "-", "_")
	if s != "" && !slices.Contains(sslModes, s) {
		return "", fmt.Errorf("ssl_mode must be one of %s", strings.Join(sslModes, ", "))
	}
	return s, nil
}

// --- 접속 대상 문법 ---

// tlsOpts는 TLS 관련 값 묶음이다. 빈 값은 다음 순위의 값을 쓴다.
type tlsOpts struct{ mode, ca, cert, key string }

func (t tlsOpts) or(o tlsOpts) tlsOpts {
	return tlsOpts{cmp.Or(t.mode, o.mode), cmp.Or(t.ca, o.ca), cmp.Or(t.cert, o.cert), cmp.Or(t.key, o.key)}
}

// address는 접속 대상 문자열을 해석한 결과다.
type address struct {
	host, socket, user, database string
	port                         int
	password                     *string
	tls                          tlsOpts
}

func (a *address) label() string {
	if a.socket != "" {
		return a.socket
	}
	if a.port == defaultPort {
		return a.host
	}
	return fmt.Sprintf("%s:%d", a.host, a.port)
}

var (
	ipv6Re = regexp.MustCompile(`^\[([^\]]+)\](?::(\d+))?$`)
	uriRe  = regexp.MustCompile(`(?i)^(?:mysql|mariadb)://(.*)$`)
	maskRe = regexp.MustCompile(`(?i)((?:mysql|mariadb)://[^:@/]*):[^@/]*@`)
)

// maskAddress는 화면에 비밀번호가 찍히지 않도록 URI의 인증 정보를 가린다.
func maskAddress(spec string) string { return maskRe.ReplaceAllString(spec, "$1:***@") }

func parsePort(v string) (int, error) {
	p, err := strconv.Atoi(v)
	if err != nil || p <= 0 || p > 65535 {
		return 0, fmt.Errorf("invalid port '%s'", v)
	}
	return p, nil
}

// setHostPort: host, host:port, [IPv6]:port, 대괄호 없는 IPv6.
func (a *address) setHostPort(hp string) (err error) {
	a.port = defaultPort
	host, port := hp, ""
	if strings.HasPrefix(hp, "[") {
		m := ipv6Re.FindStringSubmatch(hp)
		if m == nil {
			return fmt.Errorf("invalid address '%s'", hp)
		}
		host, port = m[1], m[2]
	} else if strings.Count(hp, ":") == 1 {
		host, port, _ = strings.Cut(hp, ":")
		if port == "" {
			return fmt.Errorf("invalid port ''")
		}
	}
	a.host = cmp.Or(host, "localhost")
	if port != "" {
		a.port, err = parsePort(port)
	}
	return err
}

func parseAddress(spec string) (address, error) {
	a := address{host: "localhost", port: defaultPort}
	spec = strings.TrimSpace(spec)
	m := uriRe.FindStringSubmatch(spec)
	if m == nil {
		if at := strings.LastIndex(spec, "@"); at >= 0 {
			a.user, spec = spec[:at], spec[at+1:]
		}
		if spec == "" {
			return a, fmt.Errorf("empty server address")
		}
		if strings.HasPrefix(spec, "/") || strings.HasSuffix(spec, ".sock") {
			a.socket = spec
			return a, nil
		}
		return a, a.setHostPort(spec)
	}

	rest, query, _ := strings.Cut(m[1], "?")
	hostpath := rest
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		hostpath = rest[at+1:]
		u, pw, hasPw := strings.Cut(rest[:at], ":")
		a.user = core.Unquote(u)
		if hasPw {
			pw = core.Unquote(pw)
			a.password = &pw
		}
	}
	host, db, _ := strings.Cut(hostpath, "/")
	a.database = core.Unquote(db)
	if host != "" {
		if err := a.setHostPort(core.Unquote(host)); err != nil {
			return a, err
		}
	}
	for _, kv := range core.ParseQuery(query) {
		k, v := kv[0], kv[1]
		var err error
		switch strings.ReplaceAll(strings.ToLower(k), "-", "_") {
		case "ssl_mode", "sslmode":
			a.tls.mode, err = parseSSLMode(v)
		case "ssl_ca":
			a.tls.ca = v
		case "ssl_cert":
			a.tls.cert = v
		case "ssl_key":
			a.tls.key = v
		case "socket", "unix_socket":
			a.socket = v
		case "database":
			a.database = v
		default:
			err = fmt.Errorf("unknown URI option '%s' (ssl-mode, ssl-ca, ssl-cert, ssl-key, socket, database)", k)
		}
		if err != nil {
			return a, err
		}
	}
	if host == "" && a.socket == "" {
		return a, fmt.Errorf("missing host in %s", maskAddress(spec))
	}
	return a, nil
}

// --- my.cnf ---

// readMyCnf는 my.cnf의 [client]와 [mysql] 그룹이다 ([client]가 우선). 없거나 읽을 수 없으면 빈 map.
func readMyCnf(path string) map[string]string {
	data, err := os.ReadFile(core.ExpandHome(path))
	if err != nil {
		return nil
	}
	groups := map[string]map[string]string{"client": {}, "mysql": {}}
	var group map[string]string
	for _, line := range strings.Split(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.ContainsRune("#;!", rune(line[0])) { // !include, !includedir
			continue
		}
		if line[0] == '[' {
			name, _, _ := strings.Cut(line[1:], "]")
			group = groups[strings.TrimSpace(name)]
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if group == nil || !ok {
			continue
		}
		group[strings.ReplaceAll(strings.ToLower(strings.TrimSpace(k)), "-", "_")] = cnfValue(strings.TrimSpace(v))
	}
	out := groups["mysql"]
	for k, v := range groups["client"] {
		out[k] = v
	}
	return out
}

var cnfCommentRe = regexp.MustCompile(`\s[#;].*$`)

// cnfValue는 따옴표를 벗기고, 따옴표 밖의 주석을 뗀다.
func cnfValue(v string) string {
	if v != "" && (v[0] == '"' || v[0] == '\'') {
		if end := strings.IndexByte(v[1:], v[0]); end >= 0 {
			return v[1 : 1+end]
		}
	}
	return strings.TrimSpace(cnfCommentRe.ReplaceAllString(v, ""))
}

// --- 설정 파일 ---

// own은 [defaults]와 [server:…]에 모두 쓸 수 있는 MySQL 전용 값이다 (database는 서버에만).
type own struct {
	database, defaultsFile string
	tls                    tlsOpts
}

type config = core.Config[own]

var configFormat = &core.ConfigFormat[own]{
	Spec: Spec, Env: "MYSQLTOP_CONFIG", File: "~/.mysqltop.ini",
	Keys:          []string{"ssl_mode", "ssl_ca", "ssl_cert", "ssl_key", "defaults_file"},
	ServerKeys:    []string{"database"},
	PasswordKeys:  []string{"pwd"},
	PasswordHint:  "password_env, " + passwordPrefix + "<NAME>, MYSQL_PWD, keyring, a my.cnf (defaults_file) or the prompt",
	ServerExample: "host, host:port or a socket path",
	ExpandWord:    "topology",
	Parse: func(s core.Section) (o own, err error) {
		o.database, o.defaultsFile = s.Keys["database"], s.Keys["defaults_file"]
		o.tls = tlsOpts{ca: s.Keys["ssl_ca"], cert: s.Keys["ssl_cert"], key: s.Keys["ssl_key"]}
		o.tls.mode, err = parseSSLMode(s.Keys["ssl_mode"])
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
}

// cliAuth는 명령행에서 준 값이다. 설정과 주소보다 우선한다.
type cliAuth struct {
	user, socket, database, defaultsFile string
	password                             *string
	askPassword                          bool
	port                                 int
	tls                                  tlsOpts
	expand                               bool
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
	cnf := readMyCnf(cmp.Or(cli.defaultsFile, def.defaultsFile, cfg.Own.defaultsFile, "~/.my.cnf"))
	o := ConnectOpts{
		Host: a.host, Port: a.port, Socket: cmp.Or(cli.socket, a.socket), Database: cmp.Or(cli.database, a.database, def.database),
		// mysql 클라이언트처럼 사용자 이름이 없으면 OS 로그인 이름을 쓴다.
		User:     cmp.Or(cli.user, a.user, cfg.UserFor(p.Def), cnf["user"], pw.Getenv("MYSQL_USER"), core.OSUser(), "root"),
		Password: cli.password,
	}
	if cli.port != 0 {
		o.Port = cli.port
	} else if env, err := parsePort(pw.Getenv("MYSQL_TCP_PORT")); err == nil && o.Port == defaultPort && a.socket == "" {
		o.Port = env
	}
	t := cli.tls.or(a.tls).or(def.tls).or(cfg.Own.tls)
	o.SSLMode, o.SSLCA, o.SSLCert, o.SSLKey = t.mode, t.ca, t.cert, t.key

	if o.Password == nil && o.User == a.user {
		o.Password = a.password
	}
	if o.Password == nil && !cli.askPassword {
		o.Password = pw.Find(key, o.User, append(cfg.PasswordEnvs(passwordPrefix, p.Def), "MYSQL_PWD"))
		if v, ok := cnf["password"]; ok && o.Password == nil && cmp.Or(cnf["user"], o.User) == o.User {
			o.Password = &v
		}
	}
	if o.Password == nil {
		o.Password = pw.Ask(key, o.User)
	}
	return target{p.Label, o, cli.expand || cfg.ExpandFor(p.Def)}, nil
}

// resolve는 CLI 인자와 -g 그룹을 접속 대상 목록으로 바꾼다.
func resolve(names, groups []string, cfg *config, cli cliAuth, pw *core.PasswordSource) ([]target, error) {
	label := func(addr string) (string, error) { a, err := parseAddress(addr); return a.label(), err }
	picked, err := cfg.Pick(names, groups, label)
	if err == nil && picked == nil {
		picked, err = cfg.Pick([]string{cmp.Or(pw.Getenv("MYSQL_HOST"), "localhost")}, nil, label)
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
