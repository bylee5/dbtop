package grid

import "fmt"

// 화면 코드에서 자주 쓰는 작은 도우미들.

func OrZero(v *float64) float64 {
	if v == nil {
		return 0
	}
	return *v
}

// OptText는 값이 없으면 missing을 쓴다.
func OptText(v *float64, f func(float64) string, missing string) string {
	if v == nil {
		return missing
	}
	return f(*v)
}

// OptPct는 분모가 없으면 nil이다.
func OptPct(part, whole float64) *float64 {
	if whole <= 0 {
		return nil
	}
	v := Pct(part, whole)
	return &v
}

// When은 조건이 참일 때만 text를 쓴다.
func When(cond bool, format string, args ...any) string {
	if !cond {
		return ""
	}
	return fmt.Sprintf(format, args...)
}

// WarnIf는 조건이 참이면 Warn, 아니면 Normal.
func WarnIf(cond bool) Tone {
	if cond {
		return Warn
	}
	return Normal
}

func Desc(col int) *Sort { return &Sort{Col: col, Desc: true} }

func MapRows[T any](rows []*Doc, f func(*Doc) T) []T {
	out := make([]T, len(rows))
	for i, r := range rows {
		out[i] = f(r)
	}
	return out
}

// PushFront는 맨 앞에 넣고 최대 n개만 유지한다.
func PushFront[T any](s []T, v T, n int) []T {
	out := append(make([]T, 0, min(len(s)+1, n)), v)
	return append(out, s[:min(len(s), n-1)]...)
}
