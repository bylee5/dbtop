package mssql

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

// Python판이 만든 기준 데이터(tools/mssql_golden.py)와 같은 결과가 나오는지 본다.
// MSSQLTOP_GOLDEN에 실서버 기록 파일을 주면 그것도 비교한다.

func decodeGolden(t *testing.T, v any) any {
	if v == nil {
		return nil
	}
	p := v.([]any)
	switch p[0] {
	case "b", "s", "f":
		return p[1]
	case "i":
		return int64(p[1].(float64))
	case "d":
		return grid.Decimal(p[1].(float64))
	case "t":
		at, err := time.Parse("2006-01-02T15:04:05", p[1].(string)) // 소수점 아래는 있으면 읽는다
		if err != nil {
			t.Fatal(err)
		}
		return at
	case "x":
		b, _ := hex.DecodeString(p[1].(string))
		return b
	}
	t.Fatalf("unknown type %v", p[0])
	return nil
}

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

func TestGolden(t *testing.T) {
	files, _ := filepath.Glob("testdata/*.json")
	if len(files) == 0 {
		t.Fatal("no golden files")
	}
	if f := os.Getenv("MSSQLTOP_GOLDEN"); f != "" {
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
	var g struct {
		Name  string
		Steps []struct {
			Mode  string
			Taken float64
			Sets  map[string][][][][2]any
		}
		Expect []struct {
			Mode, Title, TSV      string
			Idle                  bool
			Tones, Titles, Header []string
			Kills                 []int64
			Details               []*string
			Screens               [][3]any
		}
		Popups []string
	}
	if err := json.Unmarshal(data, &g); err != nil {
		t.Fatal(err)
	}
	app := core.NewApp(Spec, []string{g.Name}, Queries, 2, false)
	c, base := NewCollector(ConnectOpts{}), time.Now()
	for _, st := range g.Steps {
		c.queriesAt, c.dbsAt, c.backupsAt = time.Time{}, time.Time{}, time.Time{}
		c.replay = func(what string) ([][]*grid.Doc, error) {
			if st.Sets[what] == nil {
				t.Fatalf("mode %s: query %q was not made by the Python version", st.Mode, what)
			}
			var sets [][]*grid.Doc
			for _, rows := range st.Sets[what] {
				set := []*grid.Doc{}
				for _, r := range rows {
					d := grid.NewDoc()
					for _, kv := range r {
						d.Set(kv[0].(string), decodeGolden(t, kv[1]))
					}
					if e := d.Str("error"); e != "" {
						return nil, errors.New(e)
					}
					set = append(set, d)
				}
				sets = append(sets, set)
			}
			return sets, nil
		}
		snap, err := c.Collect(context.Background(), st.Mode[0], true)
		if err != nil {
			t.Fatal(err)
		}
		snap.(*Snapshot).taken = base.Add(core.Seconds(st.Taken))
		app.Cur().Apply(snap)
	}
	tones := []string{"normal", "dim", "good", "warn", "bad"}
	for _, e := range g.Expect {
		app.Mode, app.ShowIdle, app.Selected = e.Mode[0], e.Idle, 0
		what := e.Mode + grid.When(e.Idle, "+idle")
		tb := app.Table()
		diff(t, what+" title", tb.Title, e.Title)
		diff(t, what+" tsv", hideClock(tb.TSV(true)), hideClock(e.TSV))
		h := header(app.Cur())
		if app.Mode == Overview {
			h = overviewHeader(app.Servers)
		}
		diff(t, what+" header", strings.Join(h, "\n"), strings.Join(e.Header, "\n"))
		var gotTones, gotTitles, kills []string
		for _, r := range tb.Rows {
			spid := int64(0)
			if r.Kill != nil {
				spid = r.Kill.ID
			}
			title := r.Title
			if title == "" {
				title = "detail" // Python판의 기본값. 상세가 없는 행이라 보이지 않는다
			}
			gotTones, gotTitles, kills = append(gotTones, tones[r.Tone]), append(gotTitles, title), append(kills, fmt.Sprint(spid))
		}
		diff(t, what+" tones", strings.Join(gotTones, "\n"), strings.Join(e.Tones, "\n"))
		diff(t, what+" row titles", strings.Join(gotTitles, "\n"), strings.Join(e.Titles, "\n"))
		diff(t, what+" kill targets", strings.Join(kills, " "), strings.Trim(fmt.Sprint(e.Kills), "[]"))
		for i, d := range e.Details {
			if i >= len(tb.Rows) {
				break
			}
			if (d == nil) != (tb.Rows[i].Detail == nil) {
				t.Errorf("%s detail %d presence", what, i)
			} else if d != nil {
				diff(t, what+" detail", grid.Pretty(tb.Rows[i].Detail), *d)
			}
		}
		for _, s := range e.Screens {
			buf := core.NewBuffer(int(s[0].(float64)), int(s[1].(float64)))
			core.Draw(app, buf, &core.UIState{})
			diff(t, what+" screen", hideClock(buf.Text()), hideClock(s[2].(string)))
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
