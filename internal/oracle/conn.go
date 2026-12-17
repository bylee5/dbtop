package oracle

import (
	"cmp"
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
	"dbtop/internal/sqlconn"

	go_ora "github.com/sijms/go-ora/v2"
	"github.com/sijms/go-ora/v2/network"
)

type ConnectOpts struct {
	Host     string
	Port     int
	Service  string
	SID      string // 서비스 대신 SID로 접속할 때
	Instance string // RAC에서 특정 인스턴스로 접속할 때
	User     string
	Password *string
	Role     string      // sysdba, sysdg 등 (없으면 일반 접속, SYS는 sysdba)
	Options  [][2]string // go-ora의 접속 옵션 (예: SSL=enable)
	program  string      // v$session.program. 비어 있으면 AppName (테스트용)
}

const (
	defaultPort  = 1521
	loginTimeout = 15 * time.Second
	queryTimeout = 15 * time.Second
)

func (o ConnectOpts) addr() string { return net.JoinHostPort(o.Host, strconv.Itoa(o.Port)) }

// url은 드라이버에 줄 접속 문자열이다. 비밀번호가 들어 있으므로 화면에 내보내지 않는다.
func (o ConnectOpts) url() string {
	q := url.Values{}
	for _, kv := range o.Options {
		q.Add(kv[0], kv[1])
	}
	q.Set("PROGRAM", cmp.Or(o.program, AppName))
	q.Set("PREFETCH_ROWS", "500")
	q.Set("CONNECT TIMEOUT", strconv.Itoa(int(loginTimeout.Seconds())))
	// 응답이 끊긴 서버(네트워크 단절)를 붙잡고 있지 않도록 소켓에도 조금 더 긴 제한을 둔다.
	q.Set("TIMEOUT", strconv.Itoa(int((queryTimeout + 5*time.Second).Seconds())))
	for k, v := range map[string]string{"SID": o.SID, "INSTANCE NAME": o.Instance, "DBA PRIVILEGE": strings.ToUpper(o.Role)} {
		if v != "" {
			q.Set(k, v)
		}
	}
	u := url.URL{Scheme: "oracle", Host: o.addr(), Path: "/" + o.Service, RawQuery: q.Encode(),
		User: url.UserPassword(o.User, core.Deref(o.Password))}
	return u.String()
}

// conn은 서버와의 연결 하나다.
type conn struct{ *sqlconn.Conn }

func openConn(ctx context.Context, o ConnectOpts) (*conn, error) {
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	// 드라이버는 처음 접속한 서버의 문자 집합을 기억하므로 서버마다 따로 만든다.
	connector, err := go_ora.NewDriver().OpenConnector(o.url())
	if err != nil {
		return nil, err
	}
	db, err := sqlconn.Open(ctx, connector, decode)
	if err != nil {
		return nil, err
	}
	return &conn{db}, nil
}

// query는 문장을 실행해 행을 모두 읽는다. 컬럼 이름은 소문자로 바꾼다.
func (c *conn) query(ctx context.Context, sql string, args ...any) ([]*grid.Doc, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	sets, err := c.Query(ctx, sql, args...)
	if err != nil {
		if ctx.Err() != nil { // 드라이버는 시간 초과를 ORA-01013 등으로 알린다
			return nil, errors.Join(ctx.Err(), err)
		}
		return nil, err
	}
	if len(sets) == 0 {
		return nil, nil
	}
	for i, d := range sets[0] {
		sets[0][i] = d.Lower()
	}
	return sets[0], nil
}

// decode는 드라이버가 준 값을 화면 코드가 다루는 타입으로 바꾼다.
func decode(typ string, v any) any {
	switch x := v.(type) {
	case float64:
		return grid.Decimal(x)
	case string:
		if typ == "NUMBER" {
			if i, err := strconv.ParseInt(x, 10, 64); err == nil {
				return i
			}
			if f, err := strconv.ParseFloat(x, 64); err == nil {
				return grid.Decimal(f)
			}
		}
	case time.Time:
		return x.Truncate(time.Microsecond)
	}
	return v
}

// errorCode는 ORA-nnnnn의 번호다. 서버(리스너) 오류가 아니면 0.
func errorCode(err error) int {
	var e *network.OracleError
	if errors.As(err, &e) {
		return e.ErrCode
	}
	return 0
}

// lostCodes는 연결을 더 쓸 수 없는 오류다 (세션 종료, 인스턴스 종료, 리스너 오류 등).
var lostCodes = map[int]bool{28: true, 600: true, 603: true, 1012: true, 1033: true, 1034: true, 1089: true, 1090: true, 1092: true,
	2396: true, 2399: true, 3113: true, 3114: true, 3135: true, 7445: true}

// connectionLost는 새로 접속해야 하는 오류인지: 서버의 일반 SQL 오류만 연결을 유지한다.
func connectionLost(err error) bool {
	code := errorCode(err)
	return code == 0 || lostCodes[code] || code/100 == 125 || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// noiseRe: 23ai가 오류마다 붙이는 도움말 주소와 드라이버가 붙이는 위치.
var noiseRe = regexp.MustCompile(`\s*Help: https?://\S+|\s+error occur at position: \d+`)

// shortErr는 드라이버 오류를 한 줄 메시지로 만든다.
func shortErr(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout expired"
	case errors.Is(err, driver.ErrBadConn) && err.Error() == driver.ErrBadConn.Error():
		return "connection lost"
	}
	return grid.OneLine(noiseRe.ReplaceAllString(err.Error(), ""))
}

// checkURL은 접속 전에 주소가 올바른지 본다. URL 해석 오류에는 비밀번호가 들어 있을 수 있어 버린다.
func checkURL(o ConnectOpts) error {
	if _, err := url.Parse(o.url()); err != nil {
		return fmt.Errorf("invalid server address %s", cmp.Or(o.Host, "(empty)"))
	}
	return nil
}
