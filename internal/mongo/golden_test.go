package mongo

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"

	"go.mongodb.org/mongo-driver/v2/bson"
	mongodb "go.mongodb.org/mongo-driver/v2/mongo"
)

// Python판이 만든 기준 데이터(tools/mongo_golden.py)와 같은 결과가 나오는지 본다.
// MONGODBTOP_GOLDEN에 실서버 기록 파일을 주면 그것도 비교한다.

var clock = regexp.MustCompile(`\d\d:\d\d(:\d{0,2})?`)

// 실행할 때마다 다른 현재 시각을 지운다. 잘린 시각도 같은 길이로 바꾼다.
func hideClock(s string) string {
	return clock.ReplaceAllStringFunc(s, func(m string) string { return strings.Repeat("#", len(m)) })
}

func diff(t *testing.T, what, got, want string) {
	t.Helper()
	if got == want {
		return
	}
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := range max(len(g), len(w)) {
		a, b := "<none>", "<none>"
		if i < len(g) {
			a = g[i]
		}
		if i < len(w) {
			b = w[i]
		}
		if a != b {
			t.Errorf("%s line %d:\n go: %q\n py: %q", what, i, a, b)
			return
		}
	}
}

type goldenAnswer struct {
	BSON  []byte
	Code  int32
	Name  string
	Error string
}

// replay는 기록된 응답을 돌려주는 runner다.
type replay struct {
	t       *testing.T
	answers map[string]goldenAnswer
}

func (r *replay) close() {}

func (r *replay) command(_ context.Context, db string, cmd bson.D) (*grid.Doc, error) {
	key := db + " " + compact(cmd)
	a, ok := r.answers[key]
	if !ok {
		r.t.Fatalf("the Python version did not run %s", key)
	}
	if a.Code != 0 {
		return nil, mongodb.CommandError{Code: a.Code, Name: a.Name, Message: a.Error}
	}
	return toDoc(a.BSON)
}

func (r *replay) list(ctx context.Context, db string, cmd bson.D) ([]*grid.Doc, error) {
	d, err := r.command(ctx, db, cmd)
	return docs(d.Get("docs")), err
}

func TestGolden(t *testing.T) {
	files, _ := filepath.Glob("testdata/*.json")
	if len(files) == 0 {
		t.Fatal("no golden files")
	}
	if f := os.Getenv("MONGODBTOP_GOLDEN"); f != "" {
		files = append(files, f)
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) { testGolden(t, f) })
	}
}

func testGolden(t *testing.T, file string) {
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	type expected struct {
		Step                         int
		Mode, Title, TSV             string
		Idle                         bool
		Tones, Titles, Kills, Header []string
		Details                      []*string
		Screens                      [][3]any
	}
	var g struct {
		Name  string
		Steps []struct {
			Mode    string
			Taken   float64
			Answers map[string]goldenAnswer
		}
		Expect []expected
		Popups []string
	}
	if err := json.Unmarshal(data, &g); err != nil {
		t.Fatal(err)
	}
	app := core.NewApp(Spec, []string{g.Name}, Queries, 2, false)
	tones := []string{"normal", "dim", "good", "warn", "bad"}
	check := func(e expected) {
		app.Mode, app.ShowIdle, app.Selected = e.Mode[0], e.Idle, 0
		what := fmt.Sprintf("step %d %s%s", e.Step, e.Mode, grid.When(e.Idle, "+idle"))
		tb := app.Table()
		diff(t, what+" title", tb.Title, e.Title)
		diff(t, what+" tsv", hideClock(tb.TSV(true)), hideClock(e.TSV))
		h := header(app.Cur())
		if app.Mode == Overview {
			h = overviewHeader(app.Servers)
		}
		diff(t, what+" header", strings.Join(h, "\n"), strings.Join(e.Header, "\n"))
		var gotTones, titles, kills []string
		for i, r := range tb.Rows {
			kill := ""
			if r.Kill != nil {
				kill = r.Kill.What + " " + compact(r.Kill.Data)
			}
			gotTones, titles, kills = append(gotTones, tones[r.Tone]), append(titles, r.Title), append(kills, kill)
			if i < len(e.Details) {
				if d := e.Details[i]; (d == nil) != (r.More == nil) {
					t.Errorf("%s detail %d presence", what, i)
				} else if d != nil {
					diff(t, fmt.Sprintf("%s detail %d", what, i), r.More(), *d)
				}
			}
		}
		diff(t, what+" tones", strings.Join(gotTones, "\n"), strings.Join(e.Tones, "\n"))
		diff(t, what+" row titles", strings.Join(titles, "\n"), strings.Join(e.Titles, "\n"))
		diff(t, what+" kill targets", strings.Join(kills, "\n"), strings.Join(e.Kills, "\n"))
		for _, s := range e.Screens {
			buf := core.NewBuffer(int(s[0].(float64)), int(s[1].(float64)))
			core.Draw(app, buf, &core.UIState{})
			diff(t, what+" screen", hideClock(buf.Text()), hideClock(s[2].(string)))
		}
	}
	c, base := NewCollector(ConnectOpts{}), time.Now()
	for i, st := range g.Steps {
		c.dbs, c.run = nil, &replay{t, st.Answers}
		snap, err := c.Collect(context.Background(), st.Mode[0], true)
		if err != nil {
			t.Fatal(err)
		}
		snap.(*Snapshot).taken = base.Add(core.Seconds(st.Taken))
		app.Cur().Apply(snap)
		for _, e := range g.Expect {
			if e.Step == i+1 {
				check(e)
			}
		}
	}
	app.Mode, app.ShowIdle = Queries, true
	for i, in := range []any{core.HelpPopup{}, core.Picker{}} {
		app.Input = in
		buf := core.NewBuffer(120, 40)
		core.Draw(app, buf, &core.UIState{})
		diff(t, "popup", hideClock(buf.Text()), hideClock(g.Popups[i]))
	}
}
