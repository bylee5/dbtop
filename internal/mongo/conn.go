package mongo

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
	"time"

	"dbtop/internal/grid"

	"go.mongodb.org/mongo-driver/v2/bson"
	mongodb "go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/connstring"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/topology"
)

const (
	defaultTimeout = 5 * time.Second  // 서버 선택과 접속. URI에 있으면 그 값
	commandTimeout = 20 * time.Second // 명령 하나 (접속 시간 포함)
	srvPrefix      = "mongodb+srv://"
)

type ConnectOpts struct {
	URI            string
	User, Password string // URI의 인증 정보보다 우선한다
	HasPassword    bool
	AuthDB         string
	NoDirect       bool // 단일 호스트 URI여도 직접 접속을 강제하지 않는다
}

var (
	uriRe  = regexp.MustCompile(`^(mongodb(?:\+srv)?)://([^@/?]*@)?([^/?]*)(/[^?]*)?(\?.*)?$`)
	maskRe = regexp.MustCompile(`(mongodb(?:\+srv)?://)\S*@`) // 이스케이프하지 않은 "/"나 "@"가 있어도 가린다
)

// maskURI는 메시지에 비밀번호가 찍히지 않도록 URI의 인증 정보를 가린다.
func maskURI(uri string) string { return maskRe.ReplaceAllString(uri, "$1***@") }

func invalidURI(uri string, err error) error {
	// 드라이버의 메시지에 URI 조각이 들어 있어도 비밀번호는 나오지 않게 한다.
	msg := maskURI(err.Error())
	if m := uriRe.FindStringSubmatch(uri); m != nil && m[2] != "" {
		if _, pw, ok := strings.Cut(strings.TrimSuffix(m[2], "@"), ":"); ok && len(pw) > 3 { // 더 짧으면 메시지의 다른 글자까지 가려진다
			msg = strings.ReplaceAll(msg, pw, "***")
		}
	}
	return fmt.Errorf("invalid MongoDB URI: %s: %s", maskURI(uri), msg)
}

// parseURI는 SRV가 아닌 URI를 해석한다 (SRV는 DNS를 조회해야 하므로 접속할 때 해석한다).
func parseURI(uri string) (*connstring.ConnString, error) {
	if !uriRe.MatchString(uri) {
		return nil, invalidURI(uri, errors.New("must start with mongodb:// or mongodb+srv://"))
	}
	cs, err := connstring.ParseAndValidate(uri)
	if err != nil {
		return nil, invalidURI(uri, err)
	}
	return cs, nil
}

// uriHosts는 화면에 쓸 이름이다: "host:port,host:port". SRV는 도메인.
func uriHosts(uri string) (string, error) {
	if strings.HasPrefix(uri, srvPrefix) {
		m := uriRe.FindStringSubmatch(uri)
		if m == nil || m[3] == "" {
			return "", invalidURI(uri, errors.New("missing host"))
		}
		return m[3], nil
	}
	cs, err := parseURI(uri)
	if err != nil {
		return "", err
	}
	hosts := make([]string, len(cs.Hosts))
	for i, h := range cs.Hosts {
		hosts[i] = h
		if strings.HasSuffix(h, ".sock") {
			continue
		}
		if _, _, err := net.SplitHostPort(h); err != nil {
			hosts[i] = h + ":27017"
		}
		hosts[i] = strings.ToLower(hosts[i])
	}
	return strings.Join(hosts, ","), nil
}

// clientOptions: replicaSet이 없는 단일 호스트 URI는 토폴로지 탐색으로 프라이머리에 보내지 않고
// (innotop처럼) 그 노드를 모니터링하도록 직접 접속한다.
func clientOptions(o ConnectOpts) (*options.ClientOptions, error) {
	cs, err := parseURI(o.URI)
	if err != nil {
		return nil, err
	}
	c := options.Client().ApplyURI(o.URI).SetAppName(AppName)
	if !cs.ServerSelectionTimeoutSet {
		c.SetServerSelectionTimeout(defaultTimeout)
	}
	if !cs.ConnectTimeoutSet {
		c.SetConnectTimeout(defaultTimeout)
	}
	if !o.NoDirect && !strings.HasPrefix(o.URI, srvPrefix) && len(cs.Hosts) == 1 && cs.ReplicaSet == "" && !cs.DirectConnectionSet &&
		!cs.LoadBalanced {
		c.SetDirect(true)
	}
	var cred options.Credential
	if c.Auth != nil {
		cred = *c.Auth
	}
	if o.User != "" {
		cred.Username = o.User
	}
	if o.HasPassword {
		cred.Password, cred.PasswordSet = o.Password, true
	}
	if cred.Username != "" || c.Auth != nil {
		cred.AuthSource = cmp.Or(o.AuthDB, cred.AuthSource, cs.AuthSource, cs.Database, "admin")
		if needsPassword(cred.AuthMechanism) && cred.Password == "" {
			return nil, fmt.Errorf("a password is required for user %s (-p, password_env, MONGODB_PASSWORD, keyring or the prompt)", cred.Username)
		}
		c.SetAuth(cred)
	}
	if err := c.Validate(); err != nil {
		return nil, invalidURI(o.URI, err)
	}
	return c, nil
}

// needsPassword: 인증서, Kerberos, AWS, OIDC 인증은 비밀번호가 없을 수 있다.
func needsPassword(mechanism string) bool {
	switch strings.ToUpper(mechanism) {
	case "MONGODB-X509", "GSSAPI", "MONGODB-AWS", "MONGODB-OIDC":
		return false
	}
	return true
}

// memberURI는 인증 정보와 옵션은 그대로 두고 호스트만 host 하나로 바꾼다.
// replicaSet / directConnection은 빼므로 그 노드에 직접 접속한다. extra는 URI에 없을 때만 붙는다.
func memberURI(uri, host string, extra ...[2]string) (string, error) {
	m := uriRe.FindStringSubmatch(uri)
	if m == nil {
		return "", invalidURI(uri, errors.New("unrecognized format"))
	}
	key := func(p string) string { k, _, _ := strings.Cut(p, "="); return strings.ToLower(k) }
	var params, given []string
	for _, p := range strings.Split(strings.TrimPrefix(m[5], "?"), "&") {
		// srv…는 SRV 주소에만 쓸 수 있다.
		if p != "" && !slices.Contains([]string{"replicaset", "directconnection", "srvservicename", "srvmaxhosts"}, key(p)) {
			params, given = append(params, p), append(given, key(p))
		}
	}
	for _, kv := range extra {
		if !slices.Contains(given, strings.ToLower(kv[0])) {
			params = append(params, kv[0]+"="+kv[1])
		}
	}
	path, query := m[4], ""
	if params != nil {
		path, query = cmp.Or(path, "/"), "?"+strings.Join(params, "&")
	}
	return "mongodb://" + m[2] + host + path + query, nil
}

// --- 명령 실행 ---

// runner는 명령을 실행할 곳이다. 테스트에서는 기록을 돌려주는 것으로 바꾼다.
type runner interface {
	command(ctx context.Context, db string, cmd bson.D) (*grid.Doc, error)
	// list는 커서를 여는 명령(aggregate, find)의 문서 전부다.
	list(ctx context.Context, db string, cmd bson.D) ([]*grid.Doc, error)
	close()
}

type conn struct{ c *mongodb.Client }

func openConn(o ConnectOpts) (*conn, error) {
	opts, err := clientOptions(o)
	if err != nil {
		return nil, err
	}
	c, err := mongodb.Connect(opts) // 접속은 첫 명령 때 일어난다
	if err != nil {
		return nil, invalidURI(o.URI, err)
	}
	return &conn{c}, nil
}

func (c *conn) command(ctx context.Context, db string, cmd bson.D) (*grid.Doc, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	raw, err := c.c.Database(db).RunCommand(ctx, cmd).Raw()
	if err != nil {
		return nil, err
	}
	return toDoc(raw)
}

func (c *conn) list(ctx context.Context, db string, cmd bson.D) ([]*grid.Doc, error) {
	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()
	cur, err := c.c.Database(db).RunCommandCursor(ctx, cmd)
	if err != nil {
		return nil, err
	}
	defer cur.Close(ctx)
	var out []*grid.Doc
	for cur.Next(ctx) {
		d, err := toDoc(cur.Current)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, cur.Err()
}

func (c *conn) close() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c.c.Disconnect(ctx)
}

// --- 오류 ---

func commandError(err error) *mongodb.CommandError {
	var e mongodb.CommandError
	if errors.As(err, &e) && (e.Code != 0 || e.Name != "") { // 네트워크 오류도 코드 없는 CommandError로 온다
		return &e
	}
	return nil
}

// selectionError는 접속할 서버를 찾지 못한 이유다. 서버별 마지막 오류를 모은다. 아니면 "".
func selectionError(err error) string {
	var e topology.ServerSelectionError
	if !errors.As(err, &e) {
		return ""
	}
	var reasons []string
	for _, s := range e.Desc.Servers {
		if s.LastError != nil {
			if r := s.Addr.String() + ": " + rootMessage(s.LastError); !slices.Contains(reasons, r) {
				reasons = append(reasons, r)
			}
		}
	}
	if reasons == nil {
		return "no suitable server found"
	}
	return strings.Join(reasons, ", ")
}

// rootMessage는 여러 겹으로 싸인 드라이버 오류에서 원인만 남긴다.
func rootMessage(err error) string {
	for {
		var ce topology.ConnectionError
		if errors.As(err, &ce) && ce.Wrapped != nil {
			err = ce.Wrapped
			continue
		}
		return grid.OneLine(err.Error())
	}
}

// shortErr는 드라이버 오류를 짧은 메시지로 만든다. 서버 오류는 "CodeName: message".
func shortErr(err error) string {
	if e := commandError(err); e != nil {
		return cmp.Or(e.Name, fmt.Sprintf("code %d", e.Code)) + ": " + grid.OneLine(e.Message)
	}
	if s := selectionError(err); s != "" {
		return s
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout expired"
	}
	return rootMessage(err)
}
