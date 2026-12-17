package core

import (
	. "dbtop/internal/grid" // 테이블과 포맷 함수를 짧게 쓴다

	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const messageDuration = 6 * time.Second

// Mode는 대문자 키 하나로 고르는 화면이다.
type Mode struct {
	Key      byte
	Title    string
	Sessions bool   // 세션 목록을 쓰는 모드 (모드를 바꾸면 목록을 비운다)
	Empty    string // 행이 없을 때 보여 줄 문구
}

type HelpLine struct{ Key, Text string }

// Server는 모니터링 중인 서버 하나에 대해 알고 있는 모든 것이다.
type Server interface {
	Base() *BaseServer
	Apply(Snapshot)
	ClearSessions()
	// Summary는 서버 선택 팝업에 쓰는 호스트와 역할·버전. 상태가 없으면 빈 문자열.
	Summary() (host, role string)
}

// BaseServer는 Server 구현에 끼워 넣는 공통 상태다.
type BaseServer struct {
	Name    string
	Err     string
	Updated time.Time // 첫 표본 전에는 zero
}

func (b *BaseServer) Base() *BaseServer { return b }

// Spec은 도구 하나(데이터베이스 하나)의 화면 정의다.
type Spec struct {
	Name          string
	Modes         []Mode
	Overview      byte // 전체 서버 모드
	Default       byte // 전체 서버 모드에서 서버로 들어갈 때의 기본 모드
	Background    byte // 화면에 띄우지 않은 서버가 수집할 모드
	Status        byte // batch에서 헤더를 한 번만 찍는 시계열 모드
	Help          []HelpLine
	KeysHint      string
	NothingToKill string
	KillCancelled string // 확인하지 않았을 때의 문구 (기본 "cancelled")

	NewServer      func(name string) Server
	Header         func(Server) []string
	OverviewHeader func([]Server) []string
	Table          func(mode byte, s Server, showIdle bool) *Table
	OverviewTable  func([]Server) *Table
	// KillPrompt는 k / x 키를 눌렀을 때의 실제 대상과 확인 문구다.
	KillPrompt func(t KillTarget, key string) (KillTarget, string)
	// Baseline은 batch에서 첫 출력 전에 기준 표본이 필요한 모드인지.
	Baseline func(mode byte) bool
	// SampleWait는 batch에서 표본 사이에 기다릴 시간(초).
	SampleWait func(mode byte, interval float64) float64
}

func (s *Spec) Mode(key byte) *Mode {
	for i := range s.Modes {
		if s.Modes[i].Key == key {
			return &s.Modes[i]
		}
	}
	return nil
}

// ParseMode는 모드 글자(대소문자 무시)를 해석한다.
func (s *Spec) ParseMode(v string) (byte, error) {
	if len(v) == 1 {
		if m := s.Mode(strings.ToUpper(v)[0]); m != nil {
			return m.Key, nil
		}
		return 0, fmt.Errorf("unknown mode '%s'", v)
	}
	keys := make([]string, len(s.Modes))
	for i, m := range s.Modes {
		keys[i] = string(m.Key)
	}
	return 0, fmt.Errorf("mode is a single letter: %s", strings.Join(keys, " "))
}

// --- 입력 모드. App.Input이 nil이면 일반 상태다. ---

type (
	HelpPopup struct{}
	Prompt    struct {
		Kind   string // "interval" | "filter" | "kill"
		Buf    string
		Target KillTarget
		Label  string
	}
	Detail struct {
		Title, Text string
		Scroll      int
	}
	// Picker는 서버 선택 팝업: 입력한 글자로 거르고 ↑↓로 고른다.
	Picker struct {
		Query string
		Sel   int
	}
)

type ActionKind int

const (
	ActNone ActionKind = iota
	ActQuit
	ActSettings
	ActCommand
)

// Action은 키 입력 후 메인 루프가 해야 할 일이다.
type Action struct {
	Kind    ActionKind
	Command any
}

var (
	none         = Action{}
	settingsActn = Action{Kind: ActSettings}
)

func command(c any) Action { return Action{ActCommand, c} }

// App은 화면 상태와 키보드 처리. 터미널 I/O가 없다.
//
// 키는 문자열로 다룬다: 출력 가능한 문자는 그 문자 자체, 특수 키는
// "UP" "DOWN" "LEFT" "RIGHT" "PGUP" "PGDN" "HOME" "END" "ENTER" "ESC"
// "BACKSPACE" "TAB" "BTAB" "F1" "CTRL_C".
type App struct {
	Spec     *Spec
	Servers  []Server
	Server   int
	Mode     byte
	Interval float64
	Paused   bool
	ShowIdle bool
	Filter   string
	Sorts    map[byte]Sort
	Selected int
	Input    any

	lastMode  byte // 전체 서버 모드에서 Enter로 들어갈 때 돌아갈 모드
	message   string
	messageAt time.Time
}

func NewApp(spec *Spec, names []string, mode byte, interval float64, showIdle bool) *App {
	a := &App{Spec: spec, Mode: mode, Interval: interval, ShowIdle: showIdle, Sorts: map[byte]Sort{}, lastMode: mode}
	for _, n := range names {
		a.Servers = append(a.Servers, spec.NewServer(n))
	}
	if mode == spec.Overview {
		a.lastMode = spec.Default
	}
	return a
}

func (a *App) Settings() Settings {
	return Settings{a.Server, a.Mode, a.Interval, a.Paused, a.ShowIdle}
}

func (a *App) Cur() Server      { return a.Servers[a.Server] }
func (a *App) isOverview() bool { return a.Mode == a.Spec.Overview }
func (a *App) usesSessions() bool {
	m := a.Spec.Mode(a.Mode)
	return m != nil && m.Sessions
}

func (a *App) Flash(format string, args ...any) {
	a.message, a.messageAt = fmt.Sprintf(format, args...), time.Now()
}

// Message는 아직 유효한(최근) 메시지다. 없으면 "".
func (a *App) Message() string {
	if a.message != "" && time.Since(a.messageAt) < messageDuration {
		return a.message
	}
	return ""
}

func (a *App) OnMessage(msg any) {
	switch m := msg.(type) {
	case SnapshotMsg:
		if m.Server < 0 || m.Server >= len(a.Servers) {
			return
		}
		// 이미 벗어난 모드의 늦게 도착한 스냅샷은 세션 목록을 버린다
		// (세션 목록은 모드마다 다르게 걸러진다).
		if m.Server == a.Server && m.Snap.Mode() != a.Mode {
			if sm := a.Spec.Mode(m.Snap.Mode()); sm != nil && sm.Sessions {
				m.Snap.DropSessions()
			}
		}
		a.Servers[m.Server].Apply(m.Snap)
	case ErrorMsg:
		if m.Server >= 0 && m.Server < len(a.Servers) {
			a.Servers[m.Server].Base().Err = m.Err
		}
	case InfoMsg:
		a.Flash("%s", m.Text)
	}
}

// Table은 필터와 정렬을 적용한 현재 모드의 테이블이다.
func (a *App) Table() *Table {
	var t *Table
	if a.isOverview() {
		t = a.Spec.OverviewTable(a.Servers)
	} else {
		t = a.Spec.Table(a.Mode, a.Cur(), a.ShowIdle)
	}
	t.Filter(a.Filter)
	if s, ok := a.Sorts[a.Mode]; ok {
		t.Sort(&s)
	} else {
		t.Sort(nil)
	}
	return t
}

func (a *App) currentSort(t *Table) Sort {
	if s, ok := a.Sorts[a.Mode]; ok {
		return s
	}
	if t.DefaultSort != nil {
		return *t.DefaultSort
	}
	return Sort{}
}

func (a *App) setMode(m byte) Action {
	if m == a.Mode {
		return command(Refresh{})
	}
	if m != a.Spec.Overview {
		a.lastMode = m
	}
	a.Mode = m
	a.Selected = 0
	if a.usesSessions() {
		a.Cur().ClearSessions()
	}
	return settingsActn
}

func clamp(v, lo, hi int) int { return max(lo, min(v, hi)) }

func (a *App) moveSel(delta int) {
	n := len(a.Table().Rows)
	if n == 0 {
		a.Selected = 0
		return
	}
	a.Selected = clamp(min(a.Selected, n-1)+delta, 0, n-1)
}

func (a *App) selectedRow() *Row {
	rows := a.Table().Rows
	if len(rows) == 0 {
		return nil
	}
	return &rows[min(a.Selected, len(rows)-1)]
}

// printable은 글자 하나짜리 키인지.
func printable(key string) bool {
	r, n := utf8.DecodeRuneInString(key)
	return n > 0 && n == len(key) && r != utf8.RuneError && unicode.IsPrint(r)
}

func dropLast(s string) string {
	_, n := utf8.DecodeLastRuneInString(s)
	return s[:len(s)-n]
}

func (a *App) HandleKey(key string) Action {
	if key == "CTRL_C" {
		return Action{Kind: ActQuit}
	}
	in := a.Input
	a.Input = nil
	switch p := in.(type) {
	case nil:
		return a.normalKey(key)
	case Picker:
		return a.pickerKey(p, key)
	case Detail:
		lines := strings.Count(p.Text, "\n") + 1
		switch key {
		case "ESC", "q", "ENTER":
			return none
		case "DOWN", "j":
			p.Scroll = min(p.Scroll+1, lines)
		case "UP", "k":
			p.Scroll = max(p.Scroll-1, 0)
		case "PGDN", " ":
			p.Scroll = min(p.Scroll+20, lines)
		case "PGUP":
			p.Scroll = max(p.Scroll-20, 0)
		case "HOME":
			p.Scroll = 0
		case "END":
			p.Scroll = max(0, lines-10)
		}
		a.Input = p
	case Prompt:
		return a.promptKey(p, key)
	}
	return none // 도움말은 아무 키나 누르면 닫힌다
}

func (a *App) promptKey(p Prompt, key string) Action {
	if p.Kind == "kill" {
		if key == "y" || key == "Y" {
			return command(Kill{a.Server, p.Target})
		}
		a.Flash("%s", cmp.Or(a.Spec.KillCancelled, "cancelled"))
		return none
	}
	switch {
	case key == "ESC":
		return none
	case key == "ENTER":
		return a.submitPrompt(p)
	case key == "BACKSPACE":
		p.Buf = dropLast(p.Buf)
	case printable(key):
		p.Buf += key
	}
	a.Input = p
	return none
}

func (a *App) submitPrompt(p Prompt) Action {
	if p.Kind == "filter" {
		a.Filter = strings.TrimSpace(p.Buf)
		a.Selected = 0
		return none
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(p.Buf), 64)
	if err != nil || !ValidInterval(v) {
		a.Flash("invalid interval: '%s' (0.1 – 3600 seconds)", p.Buf)
		return none
	}
	a.Interval = v
	a.Flash("refresh interval set to %ss", Disp(v))
	return settingsActn
}

func ValidInterval(v float64) bool { return v >= 0.1 && v <= 3600 }

func (a *App) normalKey(key string) Action {
	if len(key) == 1 && key[0] >= 'A' && key[0] <= 'Z' && a.Spec.Mode(key[0]) != nil {
		return a.setMode(key[0])
	}
	switch key {
	case "q":
		return Action{Kind: ActQuit}
	case "?", "F1":
		a.Input = HelpPopup{}
	case "p":
		a.Paused = !a.Paused
		if a.Paused {
			a.Flash("paused")
		} else {
			a.Flash("resumed")
		}
		return settingsActn
	case "s":
		a.Input = Prompt{Kind: "interval", Buf: Disp(a.Interval)}
	case "f", "/":
		a.Input = Prompt{Kind: "filter", Buf: a.Filter}
	case "c":
		a.Filter = ""
		a.Flash("filter cleared")
	case "i":
		a.ShowIdle = !a.ShowIdle
		if a.ShowIdle {
			a.Flash("showing idle / background entries")
		} else {
			a.Flash("hiding idle entries")
		}
		return settingsActn
	case " ":
		return command(Refresh{})
	case "n", "TAB":
		return a.switchServer(1)
	case "N", "BTAB":
		return a.switchServer(-1)
	case "DOWN", "j":
		a.moveSel(1)
	case "UP":
		a.moveSel(-1)
	case "PGDN":
		a.moveSel(20)
	case "PGUP":
		a.moveSel(-20)
	case "HOME":
		a.Selected = 0
	case "END":
		a.moveSel(1 << 30)
	case ">", "RIGHT", "<", "LEFT":
		t := a.Table()
		if t.Fixed {
			a.Flash("this view has a fixed order")
			return none
		}
		s, n := a.currentSort(t), len(t.Columns)
		if key == ">" || key == "RIGHT" {
			s.Col = (s.Col + 1) % n
		} else {
			s.Col = (s.Col - 1 + n) % n
		}
		a.Sorts[a.Mode] = s
		a.Flash("sort by %s", t.Columns[s.Col].Title)
	case "r":
		s := a.currentSort(a.Table())
		s.Desc = !s.Desc
		a.Sorts[a.Mode] = s
	case "w":
		a.Input = Picker{Sel: a.Server}
	case "ENTER", "e":
		row := a.selectedRow()
		if key == "ENTER" && a.isOverview() {
			if row != nil {
				return a.focus(row.Server, a.lastMode)
			}
			return none
		}
		switch {
		case row != nil && row.Text != "":
			a.Input = Detail{Title: row.Title, Text: row.Text}
		case row != nil && row.More != nil:
			a.Input = Detail{Title: row.Title, Text: row.More()}
		case row != nil && row.Detail != nil:
			a.Input = Detail{Title: row.Title, Text: Pretty(row.Detail)}
		default:
			a.Flash("no detail available for this row")
		}
	case "k", "x":
		row := a.selectedRow()
		if row == nil || row.Kill == nil {
			a.Flash("%s", a.Spec.NothingToKill)
			return none
		}
		target, label := a.Spec.KillPrompt(*row.Kill, key)
		a.Input = Prompt{Kind: "kill", Target: target, Label: label}
	}
	return none
}

func (a *App) switchServer(delta int) Action {
	n := len(a.Servers)
	if n <= 1 {
		a.Flash("only one server configured (pass several servers or names to monitor more)")
		return none
	}
	if a.isOverview() {
		a.moveSel(delta) // 전체 서버 모드에서는 행 이동과 같다
		return none
	}
	return a.focus((a.Server+delta+n)%n, a.Mode)
}

// focus는 서버 index를 화면에 띄운다 (전체 서버 모드였으면 mode로 바꾼다).
func (a *App) focus(index int, mode byte) Action {
	a.Server = index
	if a.isOverview() {
		a.Mode = mode
	}
	if a.usesSessions() {
		a.Cur().ClearSessions()
	}
	a.Selected = 0
	a.Flash("server %d/%d: %s", index+1, len(a.Servers), a.Cur().Base().Name)
	return settingsActn
}

// PickerMatches는 이름 또는 호스트에 query가 들어간 서버 번호다 (대소문자 무시).
func (a *App) PickerMatches(query string) []int {
	q := strings.ToLower(query)
	var out []int
	for i, s := range a.Servers {
		host, _ := s.Summary()
		if strings.Contains(strings.ToLower(s.Base().Name), q) || strings.Contains(strings.ToLower(host), q) {
			out = append(out, i)
		}
	}
	return out
}

func (a *App) pickerKey(p Picker, key string) Action {
	matches := a.PickerMatches(p.Query)
	pos := max(0, slices.Index(matches, p.Sel))
	move := func(delta int) {
		if len(matches) > 0 {
			p.Sel = matches[clamp(pos+delta, 0, len(matches)-1)]
		}
	}
	search := func(q string) {
		p.Query = q
		if m := a.PickerMatches(q); !slices.Contains(m, p.Sel) {
			p.Sel = 0
			if len(m) > 0 {
				p.Sel = m[0]
			}
		}
	}
	switch {
	case key == "ESC":
		return none
	case key == "ENTER":
		if len(matches) == 0 {
			a.Flash("no server matches '%s'", p.Query)
			return none
		}
		mode := a.Mode
		if a.isOverview() {
			mode = a.lastMode
		}
		return a.focus(matches[pos], mode)
	case key == "DOWN" || key == "TAB":
		move(1)
	case key == "UP" || key == "BTAB":
		move(-1)
	case key == "PGDN":
		move(10)
	case key == "PGUP":
		move(-10)
	case key == "BACKSPACE":
		search(dropLast(p.Query))
	case printable(key):
		search(p.Query + key)
	}
	a.Input = p
	return none
}
