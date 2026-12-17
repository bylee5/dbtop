package mysql

import (
	"cmp"
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql/driver"
	"embed"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
	"dbtop/internal/sqlconn"

	mysqldb "github.com/go-sql-driver/mysql"
)

const defaultPort = 3306

type ConnectOpts struct {
	Host     string // 없으면 localhost
	Port     int    // 없으면 3306
	Socket   string // 유닉스 소켓 경로 (있으면 host/port 대신)
	User     string
	Password *string
	Database string
	SSLMode  string // 없으면 PREFERRED
	SSLCA    string
	SSLCert  string
	SSLKey   string
}

const (
	loginTimeout = 5 * time.Second
	queryTimeout = 15 * time.Second
)

// --- SQL ---

//go:embed sql/*.sql
var sqlFiles embed.FS

// mark를 붙여 processlist와 general log에서 우리 쿼리를 알아볼 수 있게 한다.
const mark = "/* mysqltop */ "

func sql(name string) string {
	b, err := sqlFiles.ReadFile("sql/" + name + ".sql")
	if err != nil {
		panic(err) // 빌드에 포함된 파일이다
	}
	return mark + strings.TrimSpace(string(b))
}

// --- 접속 ---

func tlsConfig(o ConnectOpts) (*tls.Config, error) {
	mode := cmp.Or(o.SSLMode, "PREFERRED")
	if mode == "DISABLED" {
		return nil, nil
	}
	c := &tls.Config{ServerName: o.Host}
	if o.SSLCert != "" || o.SSLKey != "" {
		cert, err := tls.LoadX509KeyPair(core.ExpandHome(o.SSLCert), core.ExpandHome(cmp.Or(o.SSLKey, o.SSLCert)))
		if err != nil {
			return nil, fmt.Errorf("TLS client certificate: %w", err)
		}
		c.Certificates = []tls.Certificate{cert}
	}
	if o.SSLCA != "" {
		pem, err := os.ReadFile(core.ExpandHome(o.SSLCA))
		if err != nil {
			return nil, fmt.Errorf("TLS CA file: %w", err)
		}
		c.RootCAs = x509.NewCertPool()
		if !c.RootCAs.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("TLS CA file: no certificate in %s", o.SSLCA)
		}
	}
	switch mode {
	case "VERIFY_IDENTITY":
	case "VERIFY_CA": // 호스트 이름만 빼고 검사한다
		c.InsecureSkipVerify = true
		c.VerifyConnection = func(s tls.ConnectionState) error {
			opts := x509.VerifyOptions{Roots: c.RootCAs, Intermediates: x509.NewCertPool()}
			for _, x := range s.PeerCertificates[1:] {
				opts.Intermediates.AddCert(x)
			}
			_, err := s.PeerCertificates[0].Verify(opts)
			return err
		}
	default: // PREFERRED, REQUIRED: 인증서를 검사하지 않는다. 오래된 서버(5.6, 5.7 초기)의 TLS도 받는다
		c.InsecureSkipVerify = true
		c.MinVersion = tls.VersionTLS10
		for _, s := range append(tls.CipherSuites(), tls.InsecureCipherSuites()...) {
			c.CipherSuites = append(c.CipherSuites, s.ID)
		}
	}
	return c, nil
}

func connConfig(o ConnectOpts) (*mysqldb.Config, error) {
	o.Host = cmp.Or(o.Host, "localhost")
	c := mysqldb.NewConfig()
	c.User, c.Passwd, c.DBName = o.User, core.Deref(o.Password), o.Database
	c.Net, c.Addr = "tcp", net.JoinHostPort(o.Host, strconv.Itoa(cmp.Or(o.Port, defaultPort)))
	if o.Socket != "" {
		c.Net, c.Addr = "unix", core.ExpandHome(o.Socket)
	}
	c.Timeout, c.ReadTimeout, c.WriteTimeout = loginTimeout, queryTimeout, queryTimeout
	c.MultiStatements = true
	c.ConnectionAttributes = "program_name:" + AppName
	c.Logger = &mysqldb.NopLogger{} // 드라이버가 화면에 직접 쓰지 않게 한다. 오류는 반환값으로 받는다
	var err error
	if c.TLS, err = tlsConfig(o); err != nil {
		return nil, err
	}
	// 비밀번호를 그대로 보내는 인증(PAM, LDAP)은 TLS가 보장될 때만 쓴다.
	preferred := o.SSLMode == "" || o.SSLMode == "PREFERRED"
	c.AllowFallbackToPlaintext = preferred
	c.AllowCleartextPasswords = c.TLS != nil && !preferred
	return c, nil
}

type conn struct{ *sqlconn.Conn }

func openConn(ctx context.Context, o ConnectOpts) (*conn, error) {
	cfg, err := connConfig(o)
	if err != nil {
		return nil, err
	}
	connector, err := mysqldb.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	db, err := sqlconn.Open(ctx, connector, decode)
	if err != nil {
		return nil, err
	}
	c := &conn{db}
	// 모니터링 연결은 메타데이터 락에 오래 묶이지 않아야 한다.
	for _, s := range []string{"SET SESSION lock_wait_timeout = 5", "SET SESSION TRANSACTION ISOLATION LEVEL READ COMMITTED"} {
		if _, err := c.query(ctx, s); err != nil && connectionLost(err) {
			c.Close()
			return nil, err
		}
	}
	return c, nil
}

// query는 문장(배치)을 실행해 결과 집합을 모두 읽는다.
func (c *conn) query(ctx context.Context, text string) ([][]*grid.Doc, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	return c.Query(ctx, text)
}

// decode는 드라이버가 준 값을 화면 코드가 다루는 타입으로 바꾼다.
func decode(typ string, v any) any {
	switch x := v.(type) {
	case float32:
		return float64(x)
	case []byte:
		s := string(x)
		switch typ {
		case "BLOB", "TINYBLOB", "MEDIUMBLOB", "LONGBLOB", "BINARY", "VARBINARY", "BIT", "GEOMETRY", "VECTOR":
			return v
		case "DECIMAL":
			if f, err := strconv.ParseFloat(s, 64); err == nil {
				return grid.Decimal(f)
			}
		case "DATETIME", "TIMESTAMP":
			if t, err := time.Parse("2006-01-02 15:04:05", s); err == nil { // 소수점 아래는 있으면 읽는다
				return t
			}
		}
		return s // 0000-00-00 같은 값은 문자열로 둔다
	}
	return v
}

// --- 오류 ---

// serverError는 서버가 돌려준 오류다. 없으면 nil.
func serverError(err error) *mysqldb.MySQLError {
	var e *mysqldb.MySQLError
	if errors.As(err, &e) {
		return e
	}
	return nil
}

func errorNumber(err error) uint16 {
	if e := serverError(err); e != nil {
		return e.Number
	}
	return 0
}

// connectionLost는 새로 접속해야 하는 오류인지: 서버가 돌려준 일반 SQL 오류면 연결을 유지한다.
func connectionLost(err error) bool {
	switch errorNumber(err) {
	case 0, 1053, 1927, 3169, 4031: // 종료 중, KILL됨(MariaDB, MySQL), 유휴 시간 초과
		return true
	}
	return false
}

// shortErr는 드라이버 오류를 한 줄 메시지로 만든다. 서버 오류에는 번호를 붙인다: "msg (1045)".
func shortErr(err error) string {
	if e := serverError(err); e != nil {
		return fmt.Sprintf("%s (%d)", grid.OneLine(e.Message), e.Number)
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded), os.IsTimeout(err):
		return "timeout expired"
	case errors.Is(err, driver.ErrBadConn), errors.Is(err, mysqldb.ErrInvalidConn):
		return "connection lost"
	case errors.Is(err, mysqldb.ErrNoTLS):
		return "TLS is required but the server does not support it"
	case errors.Is(err, mysqldb.ErrCleartextPassword):
		return "the account needs a cleartext password (PAM / LDAP): use ssl_mode REQUIRED, VERIFY_CA or VERIFY_IDENTITY"
	}
	return grid.OneLine(err.Error())
}
