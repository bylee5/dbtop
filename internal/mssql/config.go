package mssql

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"dbtop/internal/core"
)

// 서버 목록 설정 파일(~/.mssqltop.ini)과 접속 대상·인증 정보 결정.
//
// 접속 대상 문법 (CLI 인자와 설정 파일의 server 값):
//
//	[user@]host[,port | :port | \instance]
//	mssql://[user[:password]@]host[:port | \instance][/database][?ODBC속성=값&...]
//
// 비밀번호는 설정 파일에서 읽지 않는다. 찾는 순서:
// -P > password_env로 지정한 환경변수 > MSSQLTOP_PASSWORD_<NAME> > [defaults] password_env
// > MSSQL_PASSWORD > OS 키체인 > 터미널에서 입력

const passwordPrefix = "MSSQLTOP_PASSWORD_"

var encryptModes = []string{"mandatory", "no", "optional", "strict", "yes"}

func parseEncrypt(v string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(v))
	if s != "" && !slices.Contains(encryptModes, s) {
		return "", fmt.Errorf("encrypt must be one of %s", strings.Join(encryptModes, ", "))
	}
	return s, nil
}

// --- 접속 대상 문법 ---

// address는 접속 대상 문자열을 해석한 결과다.
type address struct {
	server, user, database, encrypt string
	password                        *string
	trustCert                       *bool
	options                         string
}

var (
	ipv6Re     = regexp.MustCompile(`^\[([^\]]+)\](?::(\d+))?$`)
	hostPortRe = regexp.MustCompile(`^([^:]*):(\d+)$`)
	uriRe      = regexp.MustCompile(`(?i)^(?:mssql|sqlserver)://(.*)$`)
	maskUserRe = regexp.MustCompile(`(?i)((?:mssql|sqlserver)://[^:@/]*):[^@/]*@`)
	maskPwdRe  = regexp.MustCompile(`(?i)([?&]pwd=)[^&]*`)
	pwdRe      = regexp.MustCompile(`(?i)(^|;)\s*pwd\s*=`)
)

// serverValue: host:port → host,port (ODBC 형식). host,port 와 host\instance 는 그대로.
func serverValue(hp string) string {
	if strings.ContainsAny(hp, `,\`) {
		return hp
	}
	for _, re := range []*regexp.Regexp{ipv6Re, hostPortRe} {
		if m := re.FindStringSubmatch(hp); m != nil {
			if m[2] == "" {
				return m[1]
			}
			return m[1] + "," + m[2]
		}
	}
	return hp
}

func parseAddress(spec string) (address, error) {
	var a address
	spec = strings.TrimSpace(spec)
	m := uriRe.FindStringSubmatch(spec)
	if m == nil {
		if at := strings.LastIndex(spec, "@"); at >= 0 {
			a.user, spec = spec[:at], spec[at+1:]
		}
		if spec == "" {
			return a, fmt.Errorf("empty server address")
		}
		a.server = serverValue(spec)
		return a, nil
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
	if host == "" {
		return a, fmt.Errorf("missing host in %s", maskAddress(spec))
	}
	a.server, a.database = serverValue(core.Unquote(host)), core.Unquote(db)
	var extra []string
	for _, kv := range core.ParseQuery(query) {
		k, v := kv[0], kv[1]
		var err error
		switch strings.ToLower(k) {
		case "encrypt":
			a.encrypt, err = parseEncrypt(v)
		case "trustservercertificate", "trust_cert":
			var b bool
			b, err = core.ParseBool(v)
			a.trustCert = &b
		case "driver": // ODBC 드라이버를 쓰지 않는다
		case "database", "initial catalog":
			a.database = v
		default:
			extra = append(extra, k+"="+v)
		}
		if err != nil {
			return a, fmt.Errorf("%s: %w", k, err)
		}
	}
	a.options = strings.Join(extra, ";")
	return a, nil
}

// maskAddress는 화면에 비밀번호가 찍히지 않도록 URI의 인증 정보를 가린다.
func maskAddress(spec string) string {
	return maskPwdRe.ReplaceAllString(maskUserRe.ReplaceAllString(spec, "$1:***@"), "$1***")
}

// --- 설정 파일 ---

// own은 [defaults]와 [server:…]에 모두 쓸 수 있는 SQL Server 전용 값이다 (database는 서버에만).
type own struct {
	database, encrypt string
	trustCert         *bool
	options           string
}

type config = core.Config[own]

var configFormat = &core.ConfigFormat[own]{
	Spec: Spec, Env: "MSSQLTOP_CONFIG", File: "~/.mssqltop.ini",
	Keys:          []string{"driver", "encrypt", "trust_cert", "options"}, // driver는 Python판과 파일을 같이 쓰도록 받기만 한다
	ServerKeys:    []string{"database"},
	PasswordKeys:  []string{"pwd"},
	PasswordHint:  "password_env, " + passwordPrefix + "<NAME>, MSSQL_PASSWORD, keyring or the prompt",
	ServerExample: `host, host,port or host\instance`,
	Parse: func(s core.Section) (o own, err error) {
		o.database, o.options = s.Keys["database"], s.Keys["options"]
		if pwdRe.MatchString(o.options) {
			return o, fmt.Errorf("options must not contain PWD")
		}
		if o.encrypt, err = parseEncrypt(s.Keys["encrypt"]); err == nil {
			o.trustCert, err = s.OptBool("trust_cert")
		}
		return o, err
	},
	CheckServer: func(addr string) error {
		a, err := parseAddress(addr)
		if err == nil && (a.password != nil || pwdRe.MatchString(a.options)) {
			err = fmt.Errorf("passwords are not read from the config file")
		}
		return err
	},
}

func loadConfig(path string) (*config, error) { return configFormat.Load(path) }

// describe는 --list 출력이다.
func describe(c *config) string {
	return c.Describe("(windows)", func(addr string) string { a, _ := parseAddress(addr); return a.user }, maskAddress)
}

// --- 접속 대상 결정 ---

type target struct {
	label  string
	opts   ConnectOpts
	expand bool
}

// cliAuth는 명령행에서 준 값이다. 설정과 주소보다 우선한다.
type cliAuth struct {
	user, database, encrypt string
	password                *string
	trustCert               *bool
	windowsAuth             bool // -E: 사용자 이름이 설정돼 있어도 Windows 인증
	expand                  bool
}

func joinOptions(parts ...string) string {
	var out []string
	for _, p := range parts {
		if p = strings.Trim(strings.TrimSpace(p), ";"); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, ";")
}

func makeTarget(p core.Picked[own], cfg *config, cli cliAuth, pw *core.PasswordSource) (target, error) {
	a, err := parseAddress(p.Addr)
	if err != nil {
		return target{}, err
	}
	var def own
	key := a.server
	if p.Def != nil {
		def, key = p.Def.Own, p.Def.Name
	}
	o := ConnectOpts{
		Server: a.server, Database: cmp.Or(cli.database, a.database, def.database),
		Encrypt:   cmp.Or(cli.encrypt, a.encrypt, def.encrypt, cfg.Own.encrypt),
		TrustCert: cmp.Or(cli.trustCert, a.trustCert, def.trustCert, cfg.Own.trustCert),
		Options:   joinOptions(cfg.Own.options, def.options, a.options),
	}
	if !cli.windowsAuth {
		o.User, o.Password = cmp.Or(cli.user, a.user, cfg.UserFor(p.Def)), cli.password
		if o.Password == nil && o.User == a.user {
			o.Password = a.password
		}
		if o.Password == nil && o.User != "" {
			o.Password = pw.Find(key, o.User, append(cfg.PasswordEnvs(passwordPrefix, p.Def), "MSSQL_PASSWORD"))
		}
		if o.Password == nil && o.User != "" { // 빈 비밀번호로 먼저 시도하면 로그인 실패로 기록되므로 미리 묻는다
			o.Password = pw.Ask(key, o.User)
		}
	}
	return target{p.Label, o, cli.expand || cfg.ExpandFor(p.Def)}, nil
}

// resolve는 CLI 인자와 -g 그룹을 접속 대상 목록으로 바꾼다.
func resolve(names, groups []string, cfg *config, cli cliAuth, pw *core.PasswordSource) ([]target, error) {
	label := func(addr string) (string, error) { a, err := parseAddress(addr); return a.server, err }
	picked, err := cfg.Pick(names, groups, label)
	if err == nil && picked == nil {
		picked, err = cfg.Pick([]string{cmp.Or(pw.Getenv("MSSQL_SERVER"), "localhost")}, nil, label)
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
