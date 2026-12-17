package pg

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"dbtop/internal/grid"

	"github.com/jackc/pgx/v5/pgconn"
)

// ConnectOpts의 빈 값은 libpq 기본값(PGHOST, PGUSER, ~/.pgpass 등)을 뜻한다.
type ConnectOpts struct {
	Host     string // 호스트, IP, 유닉스 소켓 디렉터리. 다중 호스트면 "h1,h2"
	Port     string // 다중 호스트면 "5432,5433"
	User     string
	Password *string
	DBName   string // 없으면 "postgres"
	SSLMode  string
	Params   map[string]string // 추가 libpq 키워드 (sslrootcert 등)
}

const (
	connectTimeout   = "5"
	statementTimeout = 15 * time.Second
)

// connParams는 접속 키워드 전체다 (비밀번호 제외).
func connParams(o ConnectOpts) map[string]string {
	kw := map[string]string{
		"dbname": "postgres", "application_name": AppName, "connect_timeout": connectTimeout,
		// 데이터베이스 인코딩이 무엇이든 UTF-8로 받는다.
		"client_encoding": "UTF8",
	}
	for k, v := range map[string]string{"dbname": o.DBName, "host": o.Host, "port": o.Port, "user": o.User, "sslmode": o.SSLMode} {
		if v != "" {
			kw[k] = v
		}
	}
	// 같은 키가 있으면 params를 쓴다 (예: application_name, target_session_attrs).
	maps.Copy(kw, o.Params)
	return kw
}

// Go 드라이버에 없는 libpq 키워드 중 무시해도 접속의 의미가 달라지지 않는 것.
var ignoredParams = []string{
	"keepalives", "keepalives_idle", "keepalives_interval", "keepalives_count", "tcp_user_timeout",
	"sslcompression", "fallback_application_name", "gsslib", "gssdelegation", "load_balance_hosts",
}

// 무시하면 보안 설정이 조용히 약해지거나 다른 서버에 접속하게 되는 것 → 오류.
var unsupportedParams = []string{"sslcrl", "sslcrldir", "requirepeer", "hostaddr"}

var tlsVersions = map[string]uint16{
	"tlsv1": tls.VersionTLS10, "tlsv1.1": tls.VersionTLS11, "tlsv1.2": tls.VersionTLS12, "tlsv1.3": tls.VersionTLS13,
}

func connConfig(o ConnectOpts) (*pgconn.Config, error) {
	kw := connParams(o)
	for _, k := range unsupportedParams {
		if kw[k] != "" {
			return nil, fmt.Errorf("parameter %s is not supported", k)
		}
	}
	if kw["gssencmode"] == "require" {
		return nil, errors.New("gssencmode=require is not supported")
	}
	for _, k := range append([]string{"gssencmode"}, ignoredParams...) {
		delete(kw, k)
	}
	var minTLS, maxTLS uint16
	for k, dst := range map[string]*uint16{"ssl_min_protocol_version": &minTLS, "ssl_max_protocol_version": &maxTLS} {
		if v := kw[k]; v != "" {
			if *dst = tlsVersions[strings.ToLower(v)]; *dst == 0 {
				return nil, fmt.Errorf("invalid %s %q", k, v)
			}
		}
		delete(kw, k)
	}
	if strings.Contains(kw["port"], ",") { // "5433," → "5433,5432"
		ports := strings.Split(kw["port"], ",")
		for i := range ports {
			if ports[i] == "" {
				ports[i] = "5432"
			}
		}
		kw["port"] = strings.Join(ports, ",")
	}

	var b strings.Builder
	esc := strings.NewReplacer(`\`, `\\`, `'`, `\'`)
	for _, k := range slices.Sorted(maps.Keys(kw)) {
		fmt.Fprintf(&b, "%s='%s' ", k, esc.Replace(kw[k]))
	}
	cfg, err := pgconn.ParseConfig(b.String())
	if err != nil {
		return nil, err
	}
	if o.Password != nil { // 접속 문자열(오류 메시지)에 넣지 않는다
		cfg.Password = *o.Password
	}
	tlsConfigs := []*tls.Config{cfg.TLSConfig}
	for _, f := range cfg.Fallbacks {
		tlsConfigs = append(tlsConfigs, f.TLSConfig)
	}
	for _, t := range tlsConfigs {
		if t != nil {
			if minTLS != 0 {
				t.MinVersion = minTLS
			}
			t.MaxVersion = maxTLS
		}
	}
	return cfg, nil
}

func openConn(ctx context.Context, o ConnectOpts) (*pgconn.PgConn, error) {
	cfg, err := connConfig(o)
	if err != nil {
		return nil, err
	}
	conn, err := pgconn.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	// 모니터링 연결은 다른 작업을 막지 않아야 한다.
	_, err = query(ctx, conn, fmt.Sprintf("SET statement_timeout = %d; SET lock_timeout = 3000; "+
		"SET idle_in_transaction_session_timeout = 60000", statementTimeout.Milliseconds()))
	if err != nil {
		closeConn(conn)
		return nil, err
	}
	return conn, nil
}

func closeConn(c *pgconn.PgConn) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c.Close(ctx)
}

// query는 simple query 프로토콜로 실행한다. 서버 측 prepared statement를 쓰지 않아
// pgbouncer 등과 호환된다. 서버의 statement_timeout이 듣지 않는 경우(네트워크 단절)를
// 대비해 클라이언트 쪽에도 조금 더 긴 제한을 둔다.
func query(ctx context.Context, conn *pgconn.PgConn, sql string) ([]*grid.Doc, error) {
	ctx, cancel := context.WithTimeout(ctx, statementTimeout+5*time.Second)
	defer cancel()
	results, err := conn.Exec(ctx, sql).ReadAll()
	if err != nil {
		return nil, err
	}
	var out []*grid.Doc
	for _, res := range results {
		if res.Err != nil {
			return nil, res.Err
		}
		for _, row := range res.Rows {
			d := grid.NewDoc()
			for i, f := range res.FieldDescriptions {
				d.Set(f.Name, decode(f.DataTypeOID, row[i]))
			}
			out = append(out, d)
		}
	}
	return out, nil
}

// decode는 텍스트 형식의 값을 해석한다. 모르는 타입은 문자열로 둔다.
func decode(oid uint32, b []byte) any {
	if b == nil {
		return nil
	}
	s := string(b)
	switch oid {
	case 16: // bool
		return s == "t"
	case 20, 21, 23, 26: // int8, int2, int4, oid
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n
		}
	case 700, 701: // float4, float8
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return f
		}
	case 1700: // numeric
		if f, err := strconv.ParseFloat(s, 64); err == nil {
			return grid.Decimal(f)
		}
	case 1007: // int4[]
		ids := []int64{}
		for _, p := range strings.Split(strings.Trim(s, "{}"), ",") {
			if n, err := strconv.ParseInt(p, 10, 64); err == nil {
				ids = append(ids, n)
			}
		}
		return ids
	case 114: // json
		if v, err := decodeJSON(b); err == nil {
			return v
		}
	}
	return strings.ToValidUTF8(s, "�")
}

// decodeJSON은 객체의 키 순서를 유지한다.
func decodeJSON(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var value func() (any, error)
	value = func() (any, error) {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case json.Number:
			if n, err := t.Int64(); err == nil {
				return n, nil
			}
			return t.Float64()
		case json.Delim:
			d, list := grid.NewDoc(), []any{}
			for dec.More() {
				key := ""
				if t == '{' {
					k, err := dec.Token()
					if err != nil {
						return nil, err
					}
					key = k.(string)
				}
				v, err := value()
				if err != nil {
					return nil, err
				}
				if t == '{' {
					d.Set(key, v)
				} else {
					list = append(list, v)
				}
			}
			if _, err := dec.Token(); err != nil { // 닫는 괄호
				return nil, err
			}
			if t == '{' {
				return d, nil
			}
			return list, nil
		}
		return tok, nil
	}
	return value()
}

// shortErr는 드라이버 오류를 한 줄 메시지로 만든다. 드라이버는 시도한 주소·TLS 조합마다
// 한 줄씩 알려 주므로 같은 줄은 한 번만, sslmode=prefer의 "TLS 없음"은 다른 원인이 있으면 뺀다.
func shortErr(err error) string {
	var lines []string
	noTLS := ""
	for _, ln := range strings.Split(err.Error(), "\n") {
		ln = grid.OneLine(ln)
		if strings.HasSuffix(ln, "server refused TLS connection") {
			noTLS = ln
		} else if ln != "" && !slices.Contains(lines, ln) {
			lines = append(lines, ln)
		}
	}
	if noTLS != "" && len(lines) < 2 { // 첫 줄은 "failed to connect to …:"
		lines = append(lines, noTLS)
	}
	return strings.Join(lines, " ")
}

func sqlState(err error) string {
	var e *pgconn.PgError
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}
