package core

import (
	"cmp"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ConfigFormat은 도구별 서버 목록 파일(~/.<도구>.ini)의 형식이다.
// T는 그 도구만의 값으로, [defaults]와 [server:…] 양쪽에 쓸 수 있다.
type ConfigFormat[T any] struct {
	Spec          *Spec
	Env, File     string   // 경로를 바꾸는 환경변수, 기본 경로
	Keys          []string // 도구만의 키
	ServerKeys    []string // 그중 서버에만 쓸 수 있는 키
	PasswordKeys  []string // 비밀번호로 보고 거부할 키
	PasswordHint  string   // 비밀번호를 대신 어디에 둘지
	ServerExample string
	AddrKey       string // 주소를 적는 키 (기본 "server")
	InlineComment string // 줄 끝 주석 문자 (기본 ";")
	ExpandWord    string // --list의 EXPAND 칸에 쓸 말 (기본 "replicas")
	Parse         func(Section) (T, error)
	CheckServer   func(addr string) error // server 값의 문법과 비밀번호 포함 여부
}

// Common은 [defaults]와 [server:…]에 모두 쓸 수 있는 값이다.
type Common[T any] struct {
	User        *string // nil이면 키가 없다. 빈 값은 기본 user를 쓰지 말라는 뜻
	PasswordEnv string
	Expand      *bool
	Own         T
}

type ServerDef[T any] struct {
	Common[T]
	Name, Server string
	Groups       []string
}

type Config[T any] struct {
	Common[T]
	Path     string
	Servers  []ServerDef[T] // 파일에 적힌 순서
	Interval float64
	Mode     byte
	Idle     bool
	Default  []string

	format *ConfigFormat[T]
}

func ExpandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~"); ok && (rest == "" || rest[0] == '/' || rest[0] == '\\') {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return p
}

func ParseBool(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on", "replicas", "topology", "members":
		return true, nil
	case "0", "false", "no", "off", "":
		return false, nil
	}
	return false, fmt.Errorf("expected yes/no, got '%s'", v)
}

// OptBool은 키가 없으면 nil이다.
func (s Section) OptBool(key string) (*bool, error) {
	v, ok := s.Opt(key)
	if !ok {
		return nil, nil
	}
	b, err := ParseBool(v)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	return &b, nil
}

func SplitList(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
}

// Unquote는 URI의 %XX를 푼다. 잘못된 값은 그대로 둔다.
func Unquote(s string) string {
	if v, err := url.PathUnescape(s); err == nil {
		return v
	}
	return s
}

// ParseQuery는 URI의 ?키=값&… 을 적힌 순서대로 돌려준다.
func ParseQuery(query string) [][2]string {
	var out [][2]string
	for _, kv := range strings.Split(query, "&") {
		if kv != "" {
			k, v, _ := strings.Cut(strings.ReplaceAll(kv, "+", " "), "=")
			out = append(out, [2]string{Unquote(k), Unquote(v)})
		}
	}
	return out
}

func Deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (f *ConfigFormat[T]) addrKey() string { return cmp.Or(f.AddrKey, "server") }

func (f *ConfigFormat[T]) path() string { return ExpandHome(cmp.Or(os.Getenv(f.Env), f.File)) }

func (f *ConfigFormat[T]) common(s Section, extra ...string) (c Common[T], err error) {
	for _, k := range append([]string{"password"}, f.PasswordKeys...) {
		if _, ok := s.Opt(k); ok {
			return c, fmt.Errorf("passwords are not read from the config file — use %s", f.PasswordHint)
		}
	}
	allowed := append(append([]string{"user", "password_env", "expand"}, f.Keys...), extra...)
	var unknown []string
	for _, k := range slices.Sorted(maps.Keys(s.Keys)) {
		if !slices.Contains(allowed, k) {
			unknown = append(unknown, k)
		}
	}
	if unknown != nil {
		return c, fmt.Errorf("unknown key(s): %s", strings.Join(unknown, ", "))
	}
	if v, ok := s.Opt("user"); ok {
		c.User = &v
	}
	c.PasswordEnv = s.Keys["password_env"]
	if c.Expand, err = s.OptBool("expand"); err != nil {
		return c, err
	}
	c.Own, err = f.Parse(s)
	return c, err
}

// Load는 설정 파일을 읽는다. 경로를 명시하지 않았고 기본 파일이 없으면 빈 설정.
func (f *ConfigFormat[T]) Load(path string) (*Config[T], error) {
	explicit := path != "" || os.Getenv(f.Env) != ""
	path = ExpandHome(cmp.Or(path, f.path()))
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		if explicit {
			return nil, fmt.Errorf("config file not found: %s", path)
		}
		return &Config[T]{format: f}, nil
	}
	if err != nil {
		return nil, err
	}
	sections, err := ParseINI(string(data), cmp.Or(f.InlineComment, ";"))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	cfg := &Config[T]{Path: path, format: f}
	for _, s := range sections {
		name, isServer := strings.CutPrefix(s.Name, "server:")
		switch {
		case s.Name == "defaults":
			err = cfg.readDefaults(s)
		case isServer:
			err = cfg.readServer(strings.TrimSpace(name), s)
		default:
			return nil, fmt.Errorf("%s: unknown section [%s] (use [defaults] or [server:NAME])", path, s.Name)
		}
		if err != nil {
			return nil, fmt.Errorf("%s [%s]: %w", path, s.Name, err)
		}
	}
	return cfg, nil
}

func (c *Config[T]) readDefaults(s Section) (err error) {
	for _, k := range c.format.ServerKeys {
		if _, ok := s.Opt(k); ok {
			return fmt.Errorf("unknown key(s): %s", k)
		}
	}
	if c.Common, err = c.format.common(s, "interval", "mode", "idle", "default"); err != nil {
		return err
	}
	if v, ok := s.Opt("interval"); ok {
		if c.Interval, err = strconv.ParseFloat(v, 64); err != nil {
			return fmt.Errorf("interval must be a number")
		}
	}
	if v, ok := s.Opt("mode"); ok {
		if c.Mode, err = c.format.Spec.ParseMode(v); err != nil {
			return err
		}
	}
	idle, err := s.OptBool("idle")
	c.Idle = idle != nil && *idle
	c.Default = SplitList(s.Keys["default"])
	return err
}

func (c *Config[T]) readServer(name string, s Section) error {
	if name == "" || strings.Contains(name, "://") || strings.Contains(name, "@") {
		return fmt.Errorf("invalid server name")
	}
	if c.Server(name) != nil {
		return fmt.Errorf("duplicate server name")
	}
	com, err := c.format.common(s, append([]string{c.format.addrKey(), "groups"}, c.format.ServerKeys...)...)
	if err != nil {
		return err
	}
	d := ServerDef[T]{Common: com, Name: name, Server: s.Keys[c.format.addrKey()], Groups: SplitList(s.Keys["groups"])}
	if d.Server == "" {
		return fmt.Errorf("'%s' is required (%s)", c.format.addrKey(), c.format.ServerExample)
	}
	if err := c.format.CheckServer(d.Server); err != nil {
		return err
	}
	c.Servers = append(c.Servers, d)
	return nil
}

func (c *Config[T]) Server(name string) *ServerDef[T] {
	for i := range c.Servers {
		if c.Servers[i].Name == name {
			return &c.Servers[i]
		}
	}
	return nil
}

func (c *Config[T]) group(name string) []*ServerDef[T] {
	var out []*ServerDef[T]
	for i := range c.Servers {
		if slices.Contains(c.Servers[i].Groups, name) {
			out = append(out, &c.Servers[i])
		}
	}
	return out
}

func (c *Config[T]) GroupNames() []string {
	var out []string
	for _, s := range c.Servers {
		for _, g := range s.Groups {
			if !slices.Contains(out, g) {
				out = append(out, g)
			}
		}
	}
	return out
}

// UserFor는 서버 설정이 먼저, 없으면 [defaults]의 사용자다.
func (c *Config[T]) UserFor(sd *ServerDef[T]) string {
	if sd != nil && sd.User != nil {
		return *sd.User
	}
	return Deref(c.User)
}

func (c *Config[T]) ExpandFor(sd *ServerDef[T]) bool {
	if sd != nil && sd.Expand != nil {
		return *sd.Expand
	}
	return c.Expand != nil && *c.Expand
}

// PasswordEnvs는 이 서버의 비밀번호를 찾을 환경변수 이름이다 (찾는 순서).
func (c *Config[T]) PasswordEnvs(prefix string, sd *ServerDef[T]) []string {
	var envs []string
	if sd != nil {
		envs = []string{sd.PasswordEnv, PasswordEnv(prefix, sd.Name)}
	}
	return slices.DeleteFunc(append(envs, c.PasswordEnv), func(e string) bool { return e == "" })
}

// Describe는 --list 출력이다. 주소에 사용자가 없고 설정에도 없으면 noUser를 보여 준다.
func (c *Config[T]) Describe(noUser string, addrUser, mask func(addr string) string) string {
	if len(c.Servers) == 0 {
		return fmt.Sprintf("no servers configured (%s not found or empty)", cmp.Or(c.Path, c.format.path()))
	}
	rows := [][5]string{{"NAME", "GROUPS", "USER", "EXPAND", strings.ToUpper(c.format.addrKey())}}
	for i := range c.Servers {
		s, expand := &c.Servers[i], ""
		if c.ExpandFor(s) {
			expand = cmp.Or(c.format.ExpandWord, "replicas")
		}
		rows = append(rows, [5]string{s.Name, strings.Join(s.Groups, ","),
			cmp.Or(addrUser(s.Server), c.UserFor(s), noUser), expand, mask(s.Server)})
	}
	var widths [4]int
	for _, r := range rows {
		for i := range widths {
			widths[i] = max(widths[i], utf8.RuneCountInString(r[i]))
		}
	}
	var b strings.Builder
	for _, r := range rows {
		for i, w := range widths {
			fmt.Fprintf(&b, "%-*s  ", w, r[i])
		}
		b.WriteString(r[4] + "\n")
	}
	return b.String() + "\n(" + c.Path + ")"
}

// Picked는 접속하기로 고른 대상이다.
type Picked[T any] struct {
	Label, Addr string
	Def         *ServerDef[T] // 설정에 없는 주소면 nil
}

// Pick은 CLI 인자(서버 이름 · 그룹 이름 · 주소)와 -g 그룹을 접속 대상 목록으로 바꾼다.
// 설정에 없는 이름은 주소로 보고 label로 표시 이름을 만든다. 아무것도 주지 않았고
// 설정의 default도 없으면 빈 목록이다. 같은 대상은 한 번만 나온다.
func (c *Config[T]) Pick(names, groups []string, label func(addr string) (string, error)) ([]Picked[T], error) {
	var out []Picked[T]
	put := func(p Picked[T]) {
		for _, o := range out {
			if o.Label == p.Label && o.Addr == p.Addr {
				return
			}
		}
		out = append(out, p)
	}
	add := func(n string, strict bool) error {
		if sd := c.Server(n); sd != nil {
			put(Picked[T]{n, sd.Server, sd})
			return nil
		}
		if members := c.group(n); members != nil {
			for _, sd := range members {
				put(Picked[T]{sd.Name, sd.Server, sd})
			}
			return nil
		}
		if strict {
			var known []string
			for _, s := range c.Servers {
				known = append(known, s.Name)
			}
			for _, g := range c.GroupNames() {
				known = append(known, "@"+g)
			}
			return fmt.Errorf("unknown server or group '%s' (configured: %s; see --list)", n, cmp.Or(strings.Join(known, ", "), "none"))
		}
		l, err := label(n)
		if err == nil {
			put(Picked[T]{l, n, nil})
		}
		return err
	}
	for _, n := range names {
		g, isGroup := strings.CutPrefix(n, "@")
		if err := add(g, isGroup); err != nil {
			return nil, err
		}
	}
	for _, g := range groups {
		if c.group(g) == nil {
			return nil, fmt.Errorf("unknown group '%s' (groups: %s)", g, cmp.Or(strings.Join(c.GroupNames(), ", "), "none"))
		}
		if err := add(g, true); err != nil {
			return nil, err
		}
	}
	if len(out) == 0 {
		for _, n := range c.Default {
			if err := add(n, true); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}
