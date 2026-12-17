package core

import (
	"context"
	"fmt"
	"os"
	"os/user"
	"regexp"
	"strings"

	"golang.org/x/term"
)

// PasswordSource는 비밀번호를 찾는다. 서버가 비밀번호를 요구할 때만 묻고,
// 같은 사용자에 대해서는 한 번만 묻는다.
type PasswordSource struct {
	Service     string // 키체인의 서비스 이름
	Getenv      func(string) string
	Keyring     func(service, user string) string // nil이면 쓰지 않는다
	Prompt      func(msg string) (string, error)  // nil이면 물을 수 없다
	DefaultUser func() string
	asked       map[string]string
}

func NewPasswordSource(ctx context.Context, service string, defaultUser func() string) *PasswordSource {
	p := &PasswordSource{Service: service, Getenv: os.Getenv, Keyring: keyringGet, DefaultUser: defaultUser}
	if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
		p.Prompt = func(msg string) (string, error) {
			old, err := term.GetState(fd)
			if err != nil {
				return "", err
			}
			fmt.Fprint(os.Stderr, msg)
			defer fmt.Fprintln(os.Stderr)
			type answer struct {
				text []byte
				err  error
			}
			ch := make(chan answer, 1)
			go func() { b, err := term.ReadPassword(fd); ch <- answer{b, err} }()
			select {
			case a := <-ch:
				return string(a.text), a.err
			case <-ctx.Done(): // Ctrl-C: 입력 대기를 버리고 터미널을 되돌린다
				term.Restore(fd, old)
				return "", ctx.Err()
			}
		}
	}
	return p
}

// Find는 환경변수와 키체인에서 찾는다 (묻지 않는다). 없으면 nil.
func (p *PasswordSource) Find(key, user string, envs []string) *string {
	for _, e := range envs {
		if v := p.Getenv(e); v != "" {
			return &v
		}
	}
	if p.Keyring != nil {
		// 서버 이름별 항목이 먼저, 없으면 사용자 이름별 항목
		for _, u := range []string{key, user} {
			if u != "" {
				if v := p.Keyring(p.Service, u); v != "" {
					return &v
				}
			}
		}
	}
	return nil
}

// Ask는 터미널에서 묻는다. 물을 수 없거나 취소하면 nil.
func (p *PasswordSource) Ask(key, user string) *string {
	if user == "" {
		user = p.DefaultUser()
	}
	if v, ok := p.asked[user]; ok {
		return &v
	}
	if p.Prompt == nil {
		return nil
	}
	v, err := p.Prompt(fmt.Sprintf("password for %s (%s): ", user, key))
	if err != nil {
		return nil
	}
	if p.asked == nil {
		p.asked = map[string]string{}
	}
	p.asked[user] = v
	return &v
}

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

// PasswordEnv는 서버 이름에 대응하는 환경변수 이름이다.
func PasswordEnv(prefix, name string) string {
	return prefix + strings.ToUpper(nonAlnum.ReplaceAllString(name, "_"))
}

// Prober는 시작할 때 접속을 확인할 수 있는 수집기다.
type Prober interface {
	Collector
	// WantsPassword는 비밀번호를 물어보면 해결될 수 있는 실패인지.
	WantsPassword(err error) bool
	User() string
	SetPassword(string)
}

// Probe는 모든 서버에 동시에 접속해 본다. 서버가 비밀번호를 요구하면 물어본 뒤 다시 접속한다.
// 결과는 서버별 오류(성공이면 nil)이고 연결은 수집기에 남는다.
func Probe(ctx context.Context, cs []Prober, keys []string, pw *PasswordSource) []error {
	errs := make([]error, len(cs))
	Parallel(len(cs), func(i int) { errs[i] = cs[i].Ping(ctx) })
	for i, c := range cs {
		if errs[i] != nil && ctx.Err() == nil && c.WantsPassword(errs[i]) {
			if v := pw.Ask(keys[i], c.User()); v != nil {
				c.SetPassword(*v)
				errs[i] = c.Ping(ctx)
			}
		}
	}
	return errs
}

// OSUser는 OS 로그인 이름이다 (Windows의 도메인은 뺀다). 알 수 없으면 "".
func OSUser() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	return u.Username[strings.LastIndex(u.Username, `\`)+1:]
}
