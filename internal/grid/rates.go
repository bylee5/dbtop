package grid

import (
	"math"
	"slices"
	"time"
)

// --- 누적 카운터 → 초당 값 ---

type Counters map[string]float64

func ReadCounters(d *Doc, names []string) Counters {
	c := make(Counters, len(names))
	for _, n := range names {
		c[n] = d.Num(n)
	}
	return c
}

// Entry는 누적 카운터를 가진 행이다.
type Entry[K comparable] interface {
	Key() K
	Counters() Counters
}

// Rated는 행 하나와 카운터별 초당 값이다. 카운터가 줄었으면(초기화 등) 0으로 본다.
type Rated[T any] struct {
	Row T
	R   Counters
}

// Rater는 누적 카운터 스냅샷 두 개로 초당 값을 만든다.
type Rater[K comparable, T Entry[K]] struct {
	Rows  []Rated[T]
	Ready bool // 비교할 이전 스냅샷이 있었는가
	prev  map[K]Counters
	taken time.Time
}

func (x *Rater[K, T]) Apply(cur []T, taken time.Time, order func(a, b Rated[T]) int) {
	x.Ready = x.prev != nil
	dt := max(taken.Sub(x.taken).Seconds(), 1e-3)
	next := make(map[K]Counters, len(cur))
	x.Rows = make([]Rated[T], 0, len(cur))
	for _, row := range cur {
		c := row.Counters()
		next[row.Key()] = c
		r := make(Counters, len(c))
		if p, ok := x.prev[row.Key()]; ok {
			for n, v := range c {
				r[n] = math.Max(0, v-p[n]) / dt
			}
		}
		x.Rows = append(x.Rows, Rated[T]{row, r})
	}
	slices.SortStableFunc(x.Rows, order)
	x.prev, x.taken = next, taken
}

func (x *Rater[K, T]) Reset() { *x = Rater[K, T]{} }
