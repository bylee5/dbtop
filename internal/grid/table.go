package grid

import (
	"sort"
	"strings"
)

// Cell은 표시할 텍스트와 정렬 키다. 숫자는 숫자순, 텍스트는 대소문자 무시 알파벳순.
type Cell struct {
	Text string
	Num  float64
	str  bool
}

// S는 텍스트 셀.
func S(text string) Cell { return Cell{Text: text, str: true} }

// N은 text로 표시하고 v로 정렬하는 숫자 셀.
func N(v float64, text string) Cell { return Cell{Text: text, Num: v} }

// NF는 v를 f로 표시하는 숫자 셀.
func NF(v float64, f func(float64) string) Cell { return Cell{Text: f(v), Num: v} }

// Opt는 값이 없을 수 있는 숫자 셀 (없으면 빈칸, 정렬에서는 맨 아래).
func Opt(v *float64, f func(float64) string) Cell {
	if v == nil {
		return Blank()
	}
	return NF(*v, f)
}

func Blank() Cell { return Cell{Num: -1} }

func compareCells(a, b Cell) int {
	if a.str != b.str { // 숫자가 문자열보다 앞에 온다
		if b.str {
			return -1
		}
		return 1
	}
	if a.str {
		return strings.Compare(strings.ToLower(a.Text), strings.ToLower(b.Text))
	}
	switch {
	case a.Num < b.Num:
		return -1
	case a.Num > b.Num:
		return 1
	}
	return 0
}

type Tone int

const (
	Normal Tone = iota
	Dim
	Good
	Warn
	Bad
)

// KillTarget은 k / x 키로 끊거나 취소할 대상이다. 의미는 Spec과 Collector가 정한다.
type KillTarget struct {
	ID     int64
	Action string
	What   string
	Data   any
}

type Row struct {
	Cells  []Cell
	Tone   Tone
	Detail *Doc
	Text   string        // Detail 대신 그대로 보여 줄 상세 텍스트
	More   func() string // 상세 텍스트가 클 때: 열 때만 만든다
	Title  string        // 상세 팝업 제목
	Kill   *KillTarget
	Server int // 전체 서버 모드: 이 행이 가리키는 서버 번호
}

// Column의 Width가 0이면 남은 공간을 모두 쓴다.
type Column struct {
	Title string
	Width int
	Right bool
}

func Col(title string, width int) Column    { return Column{title, width, false} }
func NumCol(title string, width int) Column { return Column{title, width, true} }

type Sort struct {
	Col  int
	Desc bool
}

// Table은 TUI와 batch(TSV) 출력 양쪽에 쓰인다.
type Table struct {
	Title       string
	Columns     []Column
	Rows        []Row
	DefaultSort *Sort
	Fixed       bool // 행이 원래 순서를 유지한다 (예: 시계열)
}

// Filter는 어느 셀이든 flt를 포함하는 행만 남긴다 (대소문자 무시).
func (t *Table) Filter(flt string) {
	if flt == "" {
		return
	}
	f := strings.ToLower(flt)
	var out []Row
	for _, r := range t.Rows {
		for _, c := range r.Cells {
			if strings.Contains(strings.ToLower(c.Text), f) {
				out = append(out, r)
				break
			}
		}
	}
	t.Rows = out
}

// Sort는 안정 정렬한다: 동률 행은 원래 순서를 유지한다.
func (t *Table) Sort(s *Sort) {
	if s == nil {
		s = t.DefaultSort
	}
	if t.Fixed || s == nil || s.Col >= len(t.Columns) {
		return
	}
	sort.SliceStable(t.Rows, func(i, j int) bool {
		c := compareCells(t.Rows[i].Cells[s.Col], t.Rows[j].Cells[s.Col])
		if s.Desc {
			return c > 0
		}
		return c < 0
	})
}

// TSV는 batch 모드용 탭 구분 출력이다.
func (t *Table) TSV(withHeader bool) string {
	var b strings.Builder
	if withHeader {
		for i, c := range t.Columns {
			if i > 0 {
				b.WriteByte('\t')
			}
			b.WriteString(c.Title)
		}
		b.WriteByte('\n')
	}
	clean := strings.NewReplacer("\t", " ", "\n", " ")
	for _, r := range t.Rows {
		for i, c := range r.Cells {
			if i > 0 {
				b.WriteByte('\t')
			}
			b.WriteString(clean.Replace(c.Text))
		}
		b.WriteByte('\n')
	}
	return b.String()
}
