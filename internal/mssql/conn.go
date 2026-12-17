package mssql

import (
	"cmp"
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
	"dbtop/internal/sqlconn"

	mssqldb "github.com/microsoft/go-mssqldb"
	"github.com/microsoft/go-mssqldb/msdsn"
	_ "github.com/microsoft/go-mssqldb/namedpipe"
	_ "github.com/microsoft/go-mssqldb/sharedmemory"
)

type ConnectOpts struct {
	Server    string // host, host,port, host\instance, tcp:host,port
	User      string // 없으면 Windows 인증
	Password  *string
	Database  string // 없으면 "master"
	Encrypt   string // yes / no / optional / mandatory / strict (없으면 ODBC Driver 18처럼 yes)
	TrustCert *bool
	Options   string // 추가 ODBC 속성 (예: "ApplicationIntent=ReadOnly;MultiSubnetFailover=Yes")
}

const (
	loginTimeout = 5 * time.Second
	queryTimeout = 15 * time.Second
)

// 모니터링 연결은 다른 작업을 막지 않아야 한다.
const sessionSetup = "SET NOCOUNT ON; SET LOCK_TIMEOUT 3000; SET DEADLOCK_PRIORITY LOW; " +
	"SET TRANSACTION ISOLATION LEVEL READ UNCOMMITTED;"

// splitOptions는 ODBC 연결 문자열 조각 "키=값;키={값;}"을 읽는다. 키는 소문자로 바꾼다.
func splitOptions(s string) ([][2]string, error) {
	var out [][2]string
	for s = strings.TrimLeft(s, "; \t\r\n"); s != ""; s = strings.TrimLeft(s, "; \t\r\n") {
		k, rest, ok := strings.Cut(s, "=")
		if !ok || strings.Contains(k, ";") {
			k, _, _ = strings.Cut(s, ";")
			return nil, fmt.Errorf("cannot parse options near '%s' (use Key=Value;Key2=Value2)", k)
		}
		var v string
		if rest = strings.TrimLeft(rest, " \t"); strings.HasPrefix(rest, "{") {
			end := 1
			for ; ; end++ {
				if end >= len(rest) {
					return nil, fmt.Errorf("missing '}' in option %s", strings.TrimSpace(k))
				}
				if rest[end] == '}' {
					if strings.HasPrefix(rest[end:], "}}") { // }} = 값 안의 }
						end++
						continue
					}
					break
				}
			}
			v = strings.ReplaceAll(rest[1:end], "}}", "}")
			_, s, _ = strings.Cut(rest[end+1:], ";")
		} else {
			v, s, _ = strings.Cut(rest, ";")
			v = strings.TrimSpace(v)
		}
		out = append(out, [2]string{strings.ToLower(strings.TrimSpace(k)), v})
	}
	return out, nil
}

// Go 드라이버에 그대로 넘길 수 있는 ODBC 속성 → 드라이버의 이름.
var driverOptions = map[string]string{
	"wsid": msdsn.WorkstationID, "multisubnetfailover": msdsn.MultiSubnetFailover,
	"hostnameincertificate": msdsn.HostNameInCertificate, "servercertificate": msdsn.ServerCertificate,
	"serverspn": msdsn.ServerSpn, "failover_partner": msdsn.FailoverPartner, "failoverpartnerspn": msdsn.FailoverPartnerSpn,
	"keepalive": msdsn.KeepAlive,
}

// 무시해도 모니터링 결과와 접속의 의미가 달라지지 않는 ODBC 속성.
var ignoredOptions = strings.Fields(`driver description language autotranslate quotedid ansinpw regional
	mars_connection connectretrycount connectretryinterval keepaliveinterval transparentnetworkipresolution
	ipaddresspreference columnencryption usefmtonly longasmax retryexec vectortypesupport
	querylog_on querylogfile querylogtime statslog_on statslogfile`)

func isYes(v string) bool { b, err := core.ParseBool(v); return err == nil && b }

// connConfig는 ODBC Driver 18과 같은 의미로 드라이버 설정을 만든다.
func connConfig(o ConnectOpts) (msdsn.Config, error) {
	var none msdsn.Config
	opts, err := splitOptions(o.Options)
	if err != nil {
		return none, err
	}
	kw := map[string]string{}
	appName, readOnly := AppName, false
	// 같은 키가 있으면 options 쪽을 쓴다 (예: APP=…, Database=…).
	for _, kv := range opts {
		k, v := kv[0], kv[1]
		switch k {
		case "app":
			appName = v
		case "server", "addr", "address", "network address":
			o.Server = v
		case "database":
			o.Database = v
		case "uid":
			o.User = v
		case "pwd":
			o.Password = &v
		case "trusted_connection":
			if isYes(v) {
				o.User, o.Password = "", nil
			}
		case "encrypt":
			if o.Encrypt, err = parseEncrypt(v); err != nil {
				return none, err
			}
		case "trustservercertificate":
			b := isYes(v)
			o.TrustCert = &b
		case "applicationintent":
			readOnly = strings.EqualFold(v, "ReadOnly")
		default:
			if name := driverOptions[k]; name != "" {
				kw[name] = v
			} else if !slices.Contains(ignoredOptions, k) {
				// 무시하면 보안 설정 등이 조용히 달라질 수 있으므로 오류로 알린다.
				return none, fmt.Errorf("option %s is not supported", k)
			}
		}
	}

	kw[msdsn.Encrypt] = cmp.Or(o.Encrypt, "mandatory")
	trust := o.TrustCert != nil && *o.TrustCert
	if o.Encrypt == "no" || o.Encrypt == "optional" {
		trust = true // ODBC처럼 로그인 패킷만 암호화하고 인증서는 검사하지 않는다
	}
	kw[msdsn.TrustServerCertificate] = strconv.FormatBool(trust)
	kw[msdsn.DialTimeout] = strconv.Itoa(int(loginTimeout.Seconds()))
	// 응답이 끊긴 서버(네트워크 단절)를 붙잡고 있지 않도록 소켓에도 조금 더 긴 제한을 둔다.
	kw[msdsn.ConnectionTimeout] = strconv.Itoa(int((queryTimeout + 5*time.Second).Seconds()))
	kw[msdsn.Server] = o.Server
	if rest, ok := strings.CutPrefix(o.Server, "np:"); ok && !strings.HasPrefix(rest, `\\`) {
		kw[msdsn.Pipe] = `sql\query`
		if _, inst, named := strings.Cut(rest, `\`); named {
			kw[msdsn.Pipe] = `MSSQL$` + inst + `\sql\query`
		}
	}
	var dsn strings.Builder
	for k, v := range kw {
		fmt.Fprintf(&dsn, `%s="%s";`, k, strings.ReplaceAll(v, `"`, `""`))
	}
	cfg, err := msdsn.Parse(dsn.String())
	if err != nil {
		return none, err
	}
	// 사용자 값은 연결 문자열(오류 메시지)에 넣지 않고 직접 채운다.
	cfg.AppName, cfg.Database = appName, cmp.Or(o.Database, "master")
	cfg.User, cfg.Password = o.User, core.Deref(o.Password)
	cfg.ReadOnlyIntent = readOnly
	if !strings.Contains(o.Server, `np:`) && !strings.HasPrefix(o.Server, `\\`) {
		// ODBC처럼 로컬 서버는 공유 메모리를 먼저 쓴다. 원격 명명된 파이프는 np:로 요청할 때만 쓴다.
		local := slices.Contains(cfg.Protocols, "lpc")
		cfg.Protocols = slices.DeleteFunc(cfg.Protocols, func(p string) bool { return p == "np" || p == "lpc" })
		if local {
			cfg.Protocols = append([]string{"lpc"}, cfg.Protocols...)
		}
	}
	if o.User == "" {
		err = useIntegratedAuth(&cfg)
	}
	return cfg, err
}

// conn은 서버와의 연결 하나다.
type conn struct{ *sqlconn.Conn }

func openConn(ctx context.Context, o ConnectOpts) (*conn, error) {
	cfg, err := connConfig(o)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	db, err := sqlconn.Open(ctx, mssqldb.NewConnectorConfig(cfg), decode)
	if err != nil {
		return nil, err
	}
	c := &conn{db}
	if _, err := c.query(ctx, sessionSetup); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

// query는 배치를 실행해 결과 집합을 모두 읽는다.
func (c *conn) query(ctx context.Context, sql string) ([][]*grid.Doc, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return c.Query(ctx, sql)
}

// decode는 드라이버가 준 값을 화면 코드가 다루는 타입으로 바꾼다.
func decode(typ string, v any) any {
	switch x := v.(type) {
	case []byte:
		switch typ {
		case "DECIMAL", "MONEY", "SMALLMONEY":
			if f, err := strconv.ParseFloat(string(x), 64); err == nil {
				return grid.Decimal(f)
			}
		}
	case float32:
		return float64(x)
	case time.Time:
		return x.Truncate(time.Microsecond)
	}
	return v
}

// serverError는 서버가 돌려준 오류다. 없으면 nil.
func serverError(err error) *mssqldb.Error {
	var e mssqldb.Error
	if errors.As(err, &e) {
		return &e
	}
	return nil
}

func errorNumber(err error) int32 {
	if e := serverError(err); e != nil {
		return e.Number
	}
	return 0
}

// connectionLost는 새로 접속해야 하는 오류인지: 서버의 일반 SQL 오류(심각도 20 미만)만 연결을 유지한다.
func connectionLost(err error) bool {
	e := serverError(err)
	return e == nil || e.Class >= 20
}

// shortErr는 드라이버 오류를 한 줄 메시지로 만든다. 서버 오류에는 번호를 붙인다: "msg (297)".
func shortErr(err error) string {
	if e := serverError(err); e != nil {
		all := e.All
		if len(all) == 0 {
			all = []mssqldb.Error{*e}
		}
		var parts []string
		for _, x := range all {
			if p := fmt.Sprintf("%s (%d)", grid.OneLine(x.Message), x.Number); !slices.Contains(parts, p) {
				parts = append(parts, p)
			}
		}
		return strings.Join(parts, "; ")
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout expired"
	case errors.Is(err, driver.ErrBadConn) && err.Error() == driver.ErrBadConn.Error():
		return "connection lost"
	}
	return grid.OneLine(err.Error())
}
