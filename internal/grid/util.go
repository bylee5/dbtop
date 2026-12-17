// Package grid는 값 포맷과 범용 테이블이다. TUI와 batch(TSV) 출력이 함께 쓴다.
package grid

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Decimal은 DB의 numeric 값이다. 정수면 소수점 없이 표시한다 (float64는 "3.0").
type Decimal float64

// Doc은 컬럼 순서를 기억하는 행(또는 중첩된 JSON 객체)이다.
type Doc struct {
	keys []string
	m    map[string]any
}

func NewDoc() *Doc { return &Doc{m: map[string]any{}} }

// D는 키와 값을 번갈아 받아 Doc을 만든다.
func D(kv ...any) *Doc {
	d := NewDoc()
	for i := 0; i+1 < len(kv); i += 2 {
		d.Set(kv[i].(string), kv[i+1])
	}
	return d
}

func (d *Doc) Set(k string, v any) {
	if _, ok := d.m[k]; !ok {
		d.keys = append(d.keys, k)
	}
	d.m[k] = v
}

func (d *Doc) Keys() []string {
	if d == nil {
		return nil
	}
	return d.keys
}

// Without은 키 하나를 뺀 사본이다.
func (d *Doc) Without(key string) *Doc {
	out := NewDoc()
	for _, k := range d.Keys() {
		if k != key {
			out.Set(k, d.m[k])
		}
	}
	return out
}

// Lower는 키를 소문자로 바꾼 사본이다 (컬럼 이름의 대소문자가 서버 버전마다 다를 때).
func (d *Doc) Lower() *Doc {
	out := NewDoc()
	for _, k := range d.Keys() {
		out.Set(strings.ToLower(k), d.m[k])
	}
	return out
}

// With는 키와 값을 덧붙인 사본이다.
func (d *Doc) With(kv ...any) *Doc {
	out := d.Without("")
	for i := 0; i+1 < len(kv); i += 2 {
		out.Set(kv[i].(string), kv[i+1])
	}
	return out
}

// Doc은 중첩된 객체. 없으면 nil (nil도 빈 Doc처럼 쓸 수 있다).
func (d *Doc) Doc(key string) *Doc {
	sub, _ := d.Get(key).(*Doc)
	return sub
}

// Time은 시각 값. 없으면 zero.
func (d *Doc) Time(key string) time.Time {
	t, _ := d.Get(key).(time.Time)
	return t
}

// Get은 중첩된 Doc을 키 경로를 따라 탐색한다. 없으면 nil.
func (d *Doc) Get(path ...string) any {
	var cur any = d
	for _, p := range path {
		c, ok := cur.(*Doc)
		if !ok || c == nil {
			return nil
		}
		cur = c.m[p]
	}
	return cur
}

// ToFloat는 숫자로 볼 수 있는 값을 float64로 변환한다.
func ToFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case float64:
		return x, true
	case Decimal:
		return float64(x), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	}
	return 0, false
}

// OptNum은 경로의 숫자 값. 없으면 nil.
func (d *Doc) OptNum(path ...string) *float64 {
	if f, ok := ToFloat(d.Get(path...)); ok {
		return &f
	}
	return nil
}

// Num은 경로의 숫자 값. 없으면 0.
func (d *Doc) Num(path ...string) float64 {
	f, _ := ToFloat(d.Get(path...))
	return f
}

// Str은 경로의 값을 문자열로. 없으면 빈 문자열.
func (d *Doc) Str(path ...string) string {
	v := d.Get(path...)
	if v == nil {
		return ""
	}
	return Compact(v)
}

func (d *Doc) Bool(path ...string) bool {
	b, _ := d.Get(path...).(bool)
	return b
}

func floatRepr(v float64) string {
	a := math.Abs(v)
	switch {
	case math.IsNaN(v):
		return "nan"
	case math.IsInf(v, 0):
		return strings.ToLower(strings.TrimPrefix(strconv.FormatFloat(v, 'g', -1, 64), "+"))
	case a != 0 && (a < 1e-4 || a >= 1e16):
		return strconv.FormatFloat(v, 'e', -1, 64)
	}
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

// Compact는 값을 한 줄짜리 문자열로 표현한다. 바이너리는 0x… 16진수.
func Compact(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case []byte:
		return "0x" + strings.ToUpper(hex.EncodeToString(x))
	case bool:
		if x {
			return "True"
		}
		return "False"
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return floatRepr(x)
	case Decimal:
		return Disp(float64(x))
	case time.Time: // 서버 현지 시각. 마이크로초가 없으면 생략한다
		if x.Nanosecond()/1000 == 0 {
			return x.Format("2006-01-02 15:04:05")
		}
		return x.Format("2006-01-02 15:04:05.000000")
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSpace(b.String())
}

// Pretty는 상세 팝업용 여러 줄 텍스트다. "key : value"로 정렬하고,
// 여러 줄 문자열(SQL 문장 등)은 줄바꿈을 살려 들여쓴다.
func Pretty(d *Doc) string {
	w := 0
	for _, k := range d.Keys() {
		w = max(w, utf8.RuneCountInString(k))
	}
	w = min(w, 32)
	var lines []string
	indent := func(text string) {
		for _, ln := range strings.Split(text, "\n") {
			lines = append(lines, "    "+ln)
		}
	}
	for _, k := range d.Keys() {
		v := d.m[k]
		if sub, ok := v.(*Doc); ok {
			lines = append(lines, fmt.Sprintf("%-*s :", w, k))
			if len(sub.Keys()) > 0 {
				indent(Pretty(sub))
			}
			continue
		}
		text := "NULL"
		if v != nil {
			text = Compact(v)
		}
		text = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\t", "    ").Replace(text)
		if strings.Contains(text, "\n") {
			lines = append(lines, fmt.Sprintf("%-*s :", w, k))
			indent(text)
		} else {
			lines = append(lines, fmt.Sprintf("%-*s : %s", w, k, text))
		}
	}
	return strings.Join(lines, "\n")
}

// OneLine은 여러 줄 텍스트를 공백 하나로 이어 붙인 한 줄로 만든다.
func OneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Truncate는 문자열을 최대 n자로 줄이고 말줄임표를 붙인다.
func Truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:max(0, n-1)]) + "…"
}

func isInt(v float64) bool { return !math.IsInf(v, 0) && !math.IsNaN(v) && v == math.Floor(v) }

func fixed(v float64, prec int) string { return strconv.FormatFloat(v, 'f', prec, 64) }

// Disp는 정수 값이면 소수점 없이, 아니면 최소 자릿수로 표시한다.
func Disp(v float64) string {
	if v == 0 {
		return "0"
	}
	if isInt(v) {
		return fixed(v, 0)
	}
	return floatRepr(v)
}

// FmtNum: 1234567 → "1.23M".
func FmtNum(v float64) string {
	a := math.Abs(v)
	switch {
	case a >= 1e12:
		return fixed(v/1e12, 2) + "T"
	case a >= 1e9:
		return fixed(v/1e9, 2) + "G"
	case a >= 1e6:
		return fixed(v/1e6, 2) + "M"
	case a >= 1e4:
		return fixed(v/1e3, 1) + "k"
	case isInt(v) || a >= 100:
		return fixed(v, 0)
	}
	return fixed(v, 1)
}

// FmtRate는 초당 값: FmtNum과 같지만 작은 값은 항상 소수점을 보여준다.
func FmtRate(v float64) string {
	if v == 0 {
		return "0"
	}
	if math.Abs(v) < 100 {
		return fixed(v, 1)
	}
	return FmtNum(math.Copysign(math.Floor(math.Abs(v)+0.5), v))
}

// FmtBytes: 12.3M 등.
func FmtBytes(v float64) string {
	const units = "BKMGTP"
	i := 0
	for math.Abs(v) >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fixed(v, 0) + "B"
	}
	return fixed(v, 1) + units[i:i+1]
}

// FmtSecs: "3d04h", "5h12m", "12m03s", "4.2s".
func FmtSecs(s float64) string {
	if s < 0 || math.IsInf(s, 0) || math.IsNaN(s) {
		return "-"
	}
	t := int64(s)
	d, h, m, sec := t/86400, t%86400/3600, t%3600/60, t%60
	switch {
	case d > 0:
		return fmt.Sprintf("%dd%02dh", d, h)
	case h > 0:
		return fmt.Sprintf("%dh%02dm", h, m)
	case m > 0:
		return fmt.Sprintf("%dm%02ds", m, sec)
	case s < 10:
		return fixed(s, 1) + "s"
	}
	return fmt.Sprintf("%ds", sec)
}

// FmtMs는 밀리초: 작은 값은 소수점 둘째 자리, 큰 값은 초 단위로.
func FmtMs(v float64) string {
	switch {
	case v >= 10000:
		return FmtSecs(v / 1000)
	case v >= 100:
		return fixed(v, 0) + "ms"
	}
	return fixed(v, 2) + "ms"
}

func FmtPct(v float64) string { return fixed(v, 1) + "%" }

// Fmt1은 단위 없는 소수점 한 자리.
func Fmt1(v float64) string { return fixed(v, 1) }

func Pct(part, whole float64) float64 {
	if whole > 0 {
		return part / whole * 100
	}
	return 0
}
