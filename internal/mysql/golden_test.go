package mysql

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"

	mysqldb "github.com/go-sql-driver/mysql"
)

// Python판이 만든 기준 데이터(tools/mysql_golden.py)와 같은 결과가 나오는지 본다.
// MYSQLTOP_GOLDEN에 실서버 기록 파일을 주면 그것도 비교한다.

func decodeGolden(t *testing.T, v any) any {
	if v == nil {
		return nil
	}
	p := v.([]any)
	switch p[0] {
	case "s", "f":
		return p[1]
	case "i":
		n, err := strconv.ParseInt(p[1].(string), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return n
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

type goldenAnswer struct {
	Sets  [][][][2]any
	Code  uint16
	Error string
}

func goldenSource(t *testing.T, mode string, answers map[string]goldenAnswer) func(string) ([][]*grid.Doc, error) {
	return func(sql string) ([][]*grid.Doc, error) {
		a, ok := answers[strings.Join(strings.Fields(sql), "")] // 공백 차이는 무시한다
		if !ok {
			t.Fatalf("mode %s: the Python version did not run %q", mode, grid.OneLine(sql))
		}
		if a.Code != 0 {
			return nil, &mysqldb.MySQLError{Number: a.Code, Message: a.Error}
		}
		var sets [][]*grid.Doc
		for _, rows := range a.Sets {
			set := []*grid.Doc{}
			for _, r := range rows {
				d := grid.NewDoc()
				for _, kv := range r {
					d.Set(kv[0].(string), decodeGolden(t, kv[1]))
				}
				set = append(set, d)
			}
			sets = append(sets, set)
		}
		return sets, nil
	}
}

func TestGolden(t *testing.T) {
	files, _ := filepath.Glob("testdata/*.json")
	if len(files) == 0 {
		t.Fatal("no golden files")
	}
	if f := os.Getenv("MYSQLTOP_GOLDEN"); f != "" {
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
		Step                  int
		Mode, Title, TSV      string
		Idle                  bool
		Tones, Titles, Header []string
		Kills                 []int64
		Details               []*string
		Screens               [][3]any
	}
	var g struct {
		Name  string
		Steps []struct {
			Mode  string
			Taken float64
			SQL   map[string]goldenAnswer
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
		var gotTones, gotTitles, kills []string
		for _, r := range tb.Rows {
			id := int64(0)
			if r.Kill != nil {
				id = r.Kill.ID
			}
			title := r.Title
			if title == "" {
				title = "detail" // Python판의 기본값. 상세가 없는 행이라 보이지 않는다
			}
			gotTones, gotTitles, kills = append(gotTones, tones[r.Tone]), append(gotTitles, title), append(kills, fmt.Sprint(id))
		}
		diff(t, what+" tones", strings.Join(gotTones, "\n"), strings.Join(e.Tones, "\n"))
		diff(t, what+" row titles", strings.Join(gotTitles, "\n"), strings.Join(e.Titles, "\n"))
		diff(t, what+" kill targets", strings.Join(kills, " "), strings.Trim(fmt.Sprint(e.Kills), "[]"))
		for i, d := range e.Details[:min(len(e.Details), len(tb.Rows))] {
			r := tb.Rows[i]
			if (d == nil) != (r.Detail == nil && r.Text == "") {
				t.Errorf("%s detail %d presence", what, i)
			} else if d != nil {
				got := r.Text
				if got == "" {
					got = grid.Pretty(r.Detail)
				}
				diff(t, fmt.Sprintf("%s detail %d", what, i), got, *d)
			}
		}
		for _, s := range e.Screens {
			buf := core.NewBuffer(int(s[0].(float64)), int(s[1].(float64)))
			core.Draw(app, buf, &core.UIState{})
			diff(t, what+" screen", hideClock(buf.Text()), hideClock(s[2].(string)))
		}
	}
	c, base := NewCollector(ConnectOpts{}), time.Now()
	for i, st := range g.Steps {
		c.digestsAt, c.schemas = time.Time{}, nil
		c.replay = goldenSource(t, st.Mode, st.SQL)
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
