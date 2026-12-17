package core

import (
	. "dbtop/internal/grid" // 테이블과 포맷 함수를 짧게 쓴다

	"fmt"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/width"
)

// 화면은 먼저 Buffer(문자 + 스타일 격자)에 그린 다음 터미널로 출력한다.
// 그래서 렌더링 로직을 터미널 없이 테스트할 수 있다.

// Style의 색 이름: black red green yellow blue magenta cyan white gray darkgray, ""는 기본색.
type Style struct {
	Fg, Bg                   string
	Bold, Underline, Reverse bool
}

func (s Style) over(base Style) Style {
	if s.Fg == "" {
		s.Fg = base.Fg
	}
	if s.Bg == "" {
		s.Bg = base.Bg
	}
	s.Bold = s.Bold || base.Bold
	s.Underline = s.Underline || base.Underline
	s.Reverse = s.Reverse || base.Reverse
	return s
}

// runeWidth는 폭이 모호한 문자("│", "…" 등)를 로캘과 관계없이 1칸으로 본다.
func runeWidth(r rune) int {
	if r < 0x300 {
		return 1
	}
	if unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf) {
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}

func textWidth(s string) int {
	n := 0
	for _, r := range s {
		n += runeWidth(r)
	}
	return n
}

type cell struct {
	ch    rune // 전각 문자의 오른쪽 칸은 0
	style Style
}

type Buffer struct {
	W, H  int
	cells [][]cell
}

func NewBuffer(w, h int) *Buffer {
	b := &Buffer{W: max(0, w), H: max(0, h)}
	for range b.H {
		row := make([]cell, b.W)
		for i := range row {
			row[i].ch = ' '
		}
		b.cells = append(b.cells, row)
	}
	return b
}

func (b *Buffer) fill(y, x0, x1 int, st Style) {
	if y < 0 || y >= b.H {
		return
	}
	for x := max(0, x0); x < min(b.W, x1); x++ {
		b.cells[y][x] = cell{' ', st}
	}
}

func (b *Buffer) put(y, x int, text string, st Style) int { return b.putLim(y, x, text, st, b.W) }

// putLim은 (y, x)부터 text를 쓰고 다음 x를 반환한다. limit 열에서 자른다.
func (b *Buffer) putLim(y, x int, text string, st Style, limit int) int {
	end := min(b.W, limit)
	if y < 0 || y >= b.H {
		return x
	}
	row := b.cells[y]
	for _, ch := range text {
		if unicode.IsControl(ch) {
			ch = ' '
		}
		cw := runeWidth(ch)
		if cw == 0 {
			continue
		}
		if x+cw > end {
			break
		}
		if x >= 0 {
			// 전각 문자의 반쪽을 덮어쓰면 나머지 반쪽은 공백으로 만든다.
			if row[x].ch == 0 && x > 0 {
				row[x-1].ch = ' '
			}
			row[x] = cell{ch, st}
			if cw == 2 {
				row[x+1] = cell{0, st}
			}
			if nxt := x + cw; nxt < b.W && row[nxt].ch == 0 {
				row[nxt].ch = ' '
			}
		}
		x += cw
	}
	return x
}

func (b *Buffer) Text() string {
	lines := make([]string, b.H)
	for y, row := range b.cells {
		var sb strings.Builder
		for _, c := range row {
			if c.ch != 0 {
				sb.WriteRune(c.ch)
			}
		}
		lines[y] = sb.String()
	}
	return strings.Join(lines, "\n")
}

// --- 그리기 ---

var toneStyle = map[Tone]Style{
	Normal: {},
	Dim:    {Fg: "darkgray"},
	Good:   {Fg: "green"},
	Warn:   {Fg: "yellow"},
	Bad:    {Fg: "red", Bold: true},
}

// ActionHelp는 모든 도구에 공통인 도움말 줄이다.
var ActionHelp = []HelpLine{
	{"s", "set refresh interval;  space refreshes now"},
	{"p", "pause / resume"},
	{"n / N, Tab", "next / previous server"},
	{"w", "pick a server from a list (type to filter)"},
	{"q, Ctrl-C", "quit"},
}

// UIState는 프레임 사이에 유지되는 화면 상태(테이블 스크롤 위치)다.
type UIState struct{ offset int }

func Draw(a *App, buf *Buffer, ui *UIState) {
	if buf.W <= 0 || buf.H <= 0 {
		return
	}
	var header []string
	if a.isOverview() {
		header = a.Spec.OverviewHeader(a.Servers)
	} else {
		header = a.Spec.Header(a.Cur())
	}
	// 제목 1줄, 헤더, 본문(최소 3줄), 상태 1줄. 공간이 모자라면 헤더를 줄인다.
	headerH := max(0, min(len(header), buf.H-5))
	bodyY := 1 + headerH

	drawTitle(a, buf)
	for i, line := range header[:headerH] {
		buf.put(1+i, 0, line, Style{Fg: "cyan", Bold: i == 0})
	}
	drawTable(a, buf, ui, bodyY, buf.H-1-bodyY)
	if buf.H >= 2 {
		drawStatus(a, buf, buf.H-1)
	}
	switch p := a.Input.(type) {
	case HelpPopup:
		drawHelp(a, buf)
	case Detail:
		drawDetail(buf, p)
	case Picker:
		drawPicker(a, buf, p)
	}
}

func drawTitle(a *App, buf *Buffer) {
	bar := Style{Bg: "darkgray"}
	buf.fill(0, 0, buf.W, bar)
	x := 0
	add := func(text string, st Style) { x = buf.put(0, x, text, st.over(bar)) }
	st := a.Cur().Base()
	add(" "+a.Spec.Name+" ", Style{Fg: "black", Bg: "green", Bold: true})
	add(" ", Style{})
	add(fmt.Sprintf("[%c] %s", a.Mode, a.Spec.Mode(a.Mode).Title), Style{Bold: true})
	if a.isOverview() {
		add(fmt.Sprintf("  │ %d servers  │ every %ss", len(a.Servers), Disp(a.Interval)), Style{})
	} else {
		add(fmt.Sprintf("  │ server %d/%d: %s  │ every %ss", a.Server+1, len(a.Servers), st.Name, Disp(a.Interval)), Style{})
		if !st.Updated.IsZero() {
			add("  │ "+st.Updated.Format("15:04:05"), Style{})
		}
	}
	if a.Paused {
		add("  PAUSED ", Style{Fg: "black", Bg: "yellow"})
	}
	if a.ShowIdle {
		add("  +idle", Style{Fg: "magenta"})
	}
	if a.Filter != "" {
		add("  filter: "+a.Filter, Style{Fg: "magenta"})
	}
}

type span struct{ x, w int }

// layout은 컬럼별 위치. 너비 0 컬럼은 남는 공간을 나눠 갖는다 (최소 10).
func layout(cols []Column, width int) []span {
	fixed, flex := max(0, len(cols)-1), 0
	for _, c := range cols {
		fixed += c.Width
		if c.Width == 0 {
			flex++
		}
	}
	flexW := 0
	if flex > 0 {
		flexW = max(10, (width-fixed)/flex)
	}
	out, x := make([]span, len(cols)), 0
	for i, c := range cols {
		w := c.Width
		if w == 0 {
			w = flexW
		}
		out[i] = span{x, w}
		x += w + 1
	}
	return out
}

func drawTable(a *App, buf *Buffer, ui *UIState, y0, h int) {
	if h <= 0 {
		return
	}
	st := a.Cur().Base()
	t := a.Table()
	failed := st.Err != "" && !a.isOverview()

	buf.put(y0, 0, strings.Repeat("─", buf.W), Style{})
	if failed {
		buf.put(y0, 0, " ERROR: "+st.Err+" ", Style{Fg: "red", Bold: true})
	} else {
		buf.put(y0, 0, " "+t.Title+" ", Style{Fg: "gray"})
	}
	if h <= 1 {
		return
	}

	sortCol, arrow := -1, "▲"
	if s, ok := a.Sorts[a.Mode]; !t.Fixed && (ok || t.DefaultSort != nil) {
		if !ok {
			s = *t.DefaultSort
		}
		sortCol = s.Col
		if s.Desc {
			arrow = "▼"
		}
	}
	cols := layout(t.Columns, buf.W)
	hy := y0 + 1
	hstyle := Style{Bold: true, Underline: true}
	buf.fill(hy, 0, buf.W, hstyle)
	for i, c := range t.Columns {
		title := c.Title
		if i == sortCol {
			title += arrow
		}
		putCell(buf, hy, cols[i], title, c.Right, hstyle)
	}

	visible := h - 2
	if len(t.Rows) == 0 {
		ui.offset = 0
		if !failed && h > 3 {
			msg := a.Spec.Mode(a.Mode).Empty
			if msg == "" {
				msg = "no data yet"
			}
			buf.put(y0+2, max(0, (buf.W-textWidth(msg))/2), msg, Style{Fg: "darkgray"})
		}
		return
	}
	if visible <= 0 {
		return
	}
	sel := min(a.Selected, len(t.Rows)-1)
	if sel < ui.offset {
		ui.offset = sel
	} else if sel >= ui.offset+visible {
		ui.offset = sel - visible + 1
	}
	ui.offset = max(0, min(ui.offset, len(t.Rows)-visible))
	for i, r := range t.Rows[ui.offset:min(len(t.Rows), ui.offset+visible)] {
		y := hy + 1 + i
		style := toneStyle[r.Tone]
		if ui.offset+i == sel {
			style.Reverse = true
		}
		buf.fill(y, 0, buf.W, style)
		for j, c := range r.Cells {
			putCell(buf, y, cols[j], c.Text, t.Columns[j].Right, style)
		}
	}
}

func putCell(buf *Buffer, y int, sp span, text string, right bool, st Style) {
	x := sp.x
	if right {
		x += max(0, sp.w-textWidth(text))
	}
	buf.putLim(y, x, text, st, sp.x+sp.w)
}

func drawStatus(a *App, buf *Buffer, y int) {
	if p, ok := a.Input.(Prompt); ok {
		label := p.Label + " "
		switch p.Kind {
		case "interval":
			label = "Refresh interval (seconds): "
		case "filter":
			label = "Filter (substring, empty = none): "
		}
		x := buf.put(y, 0, label, Style{Fg: "yellow", Bold: true})
		x = buf.put(y, x, p.Buf, Style{})
		buf.put(y, x, "█", Style{Fg: "yellow"})
		return
	}
	if msg := a.Message(); msg != "" {
		buf.put(y, 0, msg, Style{Fg: "yellow"})
	} else {
		buf.put(y, 0, a.Spec.KeysHint, Style{Fg: "darkgray"})
	}
}

func centered(buf *Buffer, wPct, hPct int) (x, y, w, h int) {
	w, h = buf.W*wPct/100, buf.H*hPct/100
	return (buf.W - w) / 2, (buf.H - h) / 2, w, h
}

func box(buf *Buffer, x, y, w, h int, title string) {
	if w < 2 || h < 2 {
		return
	}
	for yy := y; yy < y+h; yy++ {
		buf.fill(yy, x, x+w, Style{})
		buf.put(yy, x, "│", Style{})
		buf.put(yy, x+w-1, "│", Style{})
	}
	line := strings.Repeat("─", w-2)
	buf.put(y, x, "┌"+line+"┐", Style{})
	buf.put(y+h-1, x, "└"+line+"┘", Style{})
	buf.putLim(y, x+1, title, Style{}, x+w-1)
}

func drawHelp(a *App, buf *Buffer) {
	x, y, w, h := centered(buf, 70, 80)
	box(buf, x, y, w, h, " "+a.Spec.Name+" help — press any key ")
	lim := x + w - 1
	for i, l := range a.Spec.Help {
		if i >= h-2 {
			break
		}
		yy := y + 1 + i
		if l.Key == "" {
			buf.putLim(yy, x+1, l.Text, Style{Fg: "green", Bold: true}, lim)
			continue
		}
		xx := buf.putLim(yy, x+1, fmt.Sprintf("  %-16s", l.Key), Style{Fg: "yellow", Bold: true}, lim)
		buf.putLim(yy, xx, l.Text, Style{}, lim)
	}
}

func drawPicker(a *App, buf *Buffer, p Picker) {
	x, y, w, h := centered(buf, 60, 70)
	if w < 10 || h < 4 {
		return
	}
	box(buf, x, y, w, h, " servers — type to filter, ↑↓ select, Enter open, Esc cancel ")
	lim := x + w - 1
	xx := buf.putLim(y+1, x+2, "> ", Style{Fg: "yellow", Bold: true}, lim)
	xx = buf.putLim(y+1, xx, p.Query, Style{}, lim)
	buf.putLim(y+1, xx, "█", Style{Fg: "yellow"}, lim)
	matches := a.PickerMatches(p.Query)
	visible := h - 4
	if len(matches) == 0 {
		buf.putLim(y+3, x+2, "no matching server", Style{Fg: "darkgray"}, lim)
		return
	}
	pos := max(0, slices.Index(matches, p.Sel))
	top := max(0, min(pos-visible/2, len(matches)-visible))
	for row, i := range matches[top:min(len(matches), top+visible)] {
		st := a.Servers[i].Base()
		yy := y + 2 + row
		var base Style
		if i == matches[pos] {
			base.Reverse = true
		}
		buf.fill(yy, x+1, lim, base)
		mark := "  "
		if i == a.Server {
			mark = "* "
		}
		xx := buf.putLim(yy, x+2, mark, base, lim)
		badge, bstyle := " UP ", toneStyle[Good]
		if st.Err != "" {
			badge, bstyle = "DOWN", toneStyle[Bad]
		} else if st.Updated.IsZero() {
			badge, bstyle = "....", toneStyle[Dim]
		}
		xx = buf.putLim(yy, xx, badge, bstyle.over(base), lim)
		_, role := a.Servers[i].Summary()
		buf.putLim(yy, xx, fmt.Sprintf(" %-34s %s", st.Name, role), base, lim)
	}
}

func drawDetail(buf *Buffer, d Detail) {
	x, y, w, h := centered(buf, 90, 85)
	box(buf, x, y, w, h, " "+d.Title+" — ↑↓ PgUp PgDn scroll, Esc close ")
	lines := strings.Split(d.Text, "\n")
	for i := 0; i < h-2 && d.Scroll+i < len(lines); i++ {
		buf.putLim(y+1+i, x+1, lines[d.Scroll+i], Style{}, x+w-1)
	}
}
