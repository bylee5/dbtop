package core

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"dbtop/internal/grid"

	"github.com/gdamore/tcell/v2"
)

func TestBufferWideChars(t *testing.T) {
	b := NewBuffer(6, 1)
	b.put(0, 0, "한글ab", Style{})
	if b.Text() != "한글ab" {
		t.Errorf("%q", b.Text())
	}
	b.put(0, 1, "x", Style{}) // 전각 문자의 반쪽을 덮어쓴다
	if b.Text() != " x글ab" {
		t.Errorf("%q", b.Text())
	}
	b = NewBuffer(3, 1)
	b.put(0, 0, "가나", Style{})
	if b.Text() != "가 " {
		t.Errorf("%q", b.Text())
	}
	b.put(0, 0, "a\x00\x1b\u009bb", Style{}) // 제어 문자는 터미널로 나가지 않는다
	if b.Text() != "a  " {
		t.Errorf("%q", b.Text())
	}
}

func TestParseINI(t *testing.T) {
	got, err := ParseINI("\ufeff[DEFAULT]\nx = 1\n# c\n[a]\r\nKey = v;w ; note\r\nlong = a,\n  b\n\n; c\ny: 2 = 3\n[b]\nx =\n", ";")
	if err != nil {
		t.Fatal(err)
	}
	a, b := got[0].Keys, got[1].Keys
	if a["key"] != "v;w" || a["long"] != "a,\nb" || a["y"] != "2 = 3" || a["x"] != "1" || b["x"] != "" {
		t.Errorf("%q", got)
	}
	for _, bad := range []string{"k = v", "[a]\n[a]", "[a]\nk=1\nk=2", "[a]\nnovalue", "[a"} {
		if _, err := ParseINI(bad, ";"); err == nil {
			t.Errorf("%q: expected an error", bad)
		}
	}
}

// --- 가짜 수집기로 Worker와 화면 루프를 돌린다 ---

type fakeSnap struct{ mode byte }

func (s fakeSnap) Mode() byte  { return s.mode }
func (fakeSnap) DropSessions() {}

type fakeServer struct{ BaseServer }

func (s *fakeServer) Apply(Snapshot)            { s.Updated, s.Err = time.Now(), "" }
func (s *fakeServer) ClearSessions()            {}
func (s *fakeServer) Summary() (string, string) { return "", "" }

type fakeCollector struct {
	killed chan grid.KillTarget
	closed chan bool
	mode   func(byte) error
}

func (c *fakeCollector) Collect(_ context.Context, mode byte, _ bool) (Snapshot, error) {
	if c.mode != nil {
		if err := c.mode(mode); err != nil {
			return nil, err
		}
	}
	return fakeSnap{mode}, nil
}
func (c *fakeCollector) Kill(_ context.Context, t grid.KillTarget) (string, error) {
	c.killed <- t
	return "killed", nil
}
func (c *fakeCollector) Ping(context.Context) error { return nil }
func (c *fakeCollector) Close()                     { close(c.closed) }

func newFake() *fakeCollector {
	return &fakeCollector{killed: make(chan grid.KillTarget, 1), closed: make(chan bool)}
}

func fakeSpec() *Spec {
	table := func() *grid.Table {
		return &grid.Table{Title: "t", Columns: []grid.Column{grid.Col("이름", 0)},
			Rows: []grid.Row{{Cells: []grid.Cell{grid.S("행 하나")}, Kill: &grid.KillTarget{ID: 7}}}}
	}
	return &Spec{
		Name: "faketop", Overview: 'A', Default: 'Q', Background: 'S', Status: 'S', KeysHint: "hint",
		Modes:          []Mode{{Key: 'Q', Title: "Queries"}, {Key: 'S', Title: "Stat"}, {Key: 'A', Title: "All"}},
		NewServer:      func(n string) Server { return &fakeServer{BaseServer{Name: n}} },
		Header:         func(Server) []string { return []string{"head"} },
		OverviewHeader: func([]Server) []string { return []string{"all"} },
		Table:          func(byte, Server, bool) *grid.Table { return table() },
		OverviewTable:  func([]Server) *grid.Table { return table() },
		KillPrompt:     func(k grid.KillTarget, key string) (grid.KillTarget, string) { k.Action = key; return k, "sure?" },
	}
}

func TestPlan(t *testing.T) {
	spec := fakeSpec()
	q, a := Settings{Mode: 'Q', Interval: 1}, Settings{Mode: 'A', Interval: 2}
	for _, c := range []struct {
		s               Settings
		index, failures int
		mode            byte
		wait            float64
	}{
		{q, 0, 0, 'Q', 1}, {q, 0, 9, 'Q', 1}, {q, 1, 0, 'S', 5}, {q, 1, 3, 'S', 20}, {q, 1, 10, 'S', 30}, {a, 3, 0, 'A', 2}, {a, 3, 2, 'A', 4},
	} {
		if m, w := Plan(spec, c.s, c.index, c.failures); m != c.mode || w != c.wait {
			t.Errorf("%+v: %c %v", c, m, w)
		}
	}
}

func TestWorkerSurvivesPanicsAndErrors(t *testing.T) {
	c, n := newFake(), 0
	c.mode = func(byte) error {
		n++
		switch n {
		case 1:
			panic("boom")
		case 2:
			return errors.New("down")
		}
		return nil
	}
	w := StartWorker(context.Background(), fakeSpec(), []Collector{c}, Settings{Mode: 'Q', Interval: 0.1})
	next := func() any {
		select {
		case m := <-w.Messages():
			return m
		case <-time.After(5 * time.Second):
			t.Fatal("timeout")
			return nil
		}
	}
	if m, ok := next().(ErrorMsg); !ok || !strings.Contains(m.Err, "boom") {
		t.Error(m)
	}
	if m := next(); m != (ErrorMsg{0, "down"}) {
		t.Error(m)
	}
	if _, ok := next().(SnapshotMsg); !ok {
		t.Error("expected a snapshot")
	}
	w.Stop()
	<-c.closed
}

func TestTUILoop(t *testing.T) {
	scr := tcell.NewSimulationScreen("UTF-8")
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()
	scr.SetSize(60, 12)
	c := newFake()
	app := NewApp(fakeSpec(), []string{"s1"}, 'Q', 0.2, false)
	done := make(chan error, 1)
	go func() { done <- runLoop(context.Background(), scr, app, []Collector{c}) }()

	waitFor := func(text string) {
		t.Helper()
		seen := ""
		for range 100 {
			var b strings.Builder
			for i := range 60 * 12 {
				ch, _, w := scr.Get(i%60, i/60)
				if w > 0 {
					b.WriteString(ch)
				}
			}
			if seen = b.String(); strings.Contains(seen, text) {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%q not on screen: %q", text, seen)
	}
	key := func(r rune) { scr.InjectKey(tcell.KeyRune, r, tcell.ModNone) }
	waitFor("[Q] Queries")
	waitFor("hint")
	key('k')
	waitFor("sure?")
	key('y')
	select {
	case k := <-c.killed:
		if k != (grid.KillTarget{ID: 7, Action: "k"}) {
			t.Error(k)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("kill not delivered")
	}
	waitFor("killed")
	scr.InjectKey(tcell.KeyCtrlC, 0, tcell.ModCtrl)
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not quit")
	}
	<-c.closed
}
