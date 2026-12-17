package pg

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

// Python판이 만든 기준 데이터(tools/pg_golden.py)와 같은 결과가 나오는지 본다.

func decodeGolden(t *testing.T, v any) any {
	if v == nil {
		return nil
	}
	p := v.([]any)
	switch p[0] {
	case "b", "s":
		return p[1]
	case "i":
		return int64(p[1].(float64))
	case "f":
		return p[1]
	case "d":
		return grid.Decimal(p[1].(float64))
	case "l":
		out := []int64{}
		for _, x := range p[1].([]any) {
			out = append(out, int64(x.(float64)))
		}
		return out
	case "j":
		return goldenDoc(t, p[1].([]any))
	}
	t.Fatalf("unknown type %v", p[0])
	return nil
}

func goldenDoc(t *testing.T, pairs []any) *grid.Doc {
	d := grid.NewDoc()
	for _, kv := range pairs {
		p := kv.([]any)
		d.Set(p[0].(string), decodeGolden(t, p[1]))
	}
	return d
}

var clock = regexp.MustCompile(`\d\d:\d\d(:\d{0,2})?`)

// normalize는 실행할 때마다 다른 부분을 지운다. Python판의 W 모드는 동률 행의 순서가 정해져 있지 않다.
func normalize(mode, s string) string {
	s = clock.ReplaceAllStringFunc(s, func(m string) string { return strings.Repeat("#", len(m)) })
	if mode == "W" {
		lines := strings.Split(s, "\n")
		slices.Sort(lines)
		s = strings.Join(lines, "\n")
	}
	return s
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

func TestGolden(t *testing.T) {
	files, _ := filepath.Glob("testdata/*.json")
	if len(files) == 0 {
		t.Fatal("no golden files")
	}
	tones := []string{"normal", "dim", "good", "warn", "bad"}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var g struct {
				Name    string
				Version int
				Steps   []struct {
					Mode  string
					Taken float64
					Rows  map[string][][]any
				}
				Expect []struct {
					Mode, Title, TSV string
					Idle             bool
					Tones, Header    []string
					Details          []*string
					Screens          [][3]any
				}
				Popups []string
			}
			if err := json.Unmarshal(data, &g); err != nil {
				t.Fatal(err)
			}
			app := core.NewApp(Spec, []string{g.Name}, Queries, 2, false)
			c := NewCollector(ConnectOpts{})
			c.version = g.Version
			base := time.Now()
			for _, st := range g.Steps {
				c.statementsAt, c.sizesAt = time.Time{}, time.Time{}
				c.replay = func(what string) ([]*grid.Doc, error) {
					var rows []*grid.Doc
					for _, r := range st.Rows[what] {
						d := goldenDoc(t, r)
						if e := d.Str("error"); e != "" {
							return nil, errors.New(e)
						}
						rows = append(rows, d)
					}
					return rows, nil
				}
				snap, err := c.Collect(context.Background(), st.Mode[0], true)
				if err != nil {
					t.Fatal(err)
				}
				snap.(*Snapshot).taken = base.Add(core.Seconds(st.Taken))
				app.Cur().Apply(snap)
			}
			for _, e := range g.Expect {
				app.Mode, app.ShowIdle, app.Selected = e.Mode[0], e.Idle, 0
				what := e.Mode
				if e.Idle {
					what += "+idle"
				}
				tb := app.Table()
				diff(t, what+" title", tb.Title, e.Title)
				diff(t, what+" tsv", normalize(e.Mode, tb.TSV(true)), normalize(e.Mode, e.TSV))
				diff(t, what+" header", strings.Join(header(app.Cur()), "\n"), strings.Join(e.Header, "\n"))
				if e.Mode != "W" {
					var got []string
					for _, r := range tb.Rows {
						got = append(got, tones[r.Tone])
					}
					diff(t, what+" tones", strings.Join(got, "\n"), strings.Join(e.Tones, "\n"))
				}
				for i, d := range e.Details {
					if (d == nil) != (tb.Rows[i].Detail == nil) {
						t.Errorf("%s detail %d presence", what, i)
					} else if d != nil {
						diff(t, what+" detail", grid.Pretty(tb.Rows[i].Detail), *d)
					}
				}
				for i, s := range e.Screens {
					if e.Mode == "W" && i > 0 {
						continue // 작은 화면에서는 어느 동률 행이 잘리는지가 정해져 있지 않다
					}
					buf := core.NewBuffer(int(s[0].(float64)), int(s[1].(float64)))
					core.Draw(app, buf, &core.UIState{})
					diff(t, what+" screen", normalize(e.Mode, buf.Text()), normalize(e.Mode, s[2].(string)))
				}
			}
			app.Mode, app.ShowIdle = Queries, true
			for i, in := range []any{core.HelpPopup{}, core.Picker{}} {
				app.Input = in
				buf := core.NewBuffer(120, 40)
				core.Draw(app, buf, &core.UIState{})
				diff(t, "popup", normalize("", buf.Text()), normalize("", g.Popups[i]))
			}
		})
	}
}
