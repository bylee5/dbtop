package core

import (
	"cmp"
	"slices"
)

// Chain은 블로킹 체인에서 세션 하나의 위치다.
type Chain struct {
	Index    int // 원래 목록에서의 위치
	Depth    int // 0 = 체인의 머리(다른 세션을 막고 있지만 자신은 막히지 않음)
	Blocking int // 이 세션 뒤에 (직간접으로) 막혀 있는 세션 수
}

// BlockingChains는 세션 n개를 블로킹 트리 순서(머리 → 막힌 세션들, 깊이 우선)로 정렬한다.
// blockedBy는 막고 있는 세션 번호(없으면 0), waited는 같은 부모 아래에서 먼저 보여 줄 정도다.
// 순환(교착 상태가 아직 해소되지 않은 순간 등)이 있어도 끝난다.
func BlockingChains(n int, id, blockedBy func(i int) int64, waited func(i int) float64) []Chain {
	byID := make(map[int64]int, n)
	for i := range n {
		byID[id(i)] = i
	}
	children := map[int64][]int64{}
	for i := range n {
		if b := blockedBy(i); b != 0 && b != id(i) {
			children[b] = append(children[b], id(i))
		}
	}
	counts := map[int64]int{}
	count := func(top int64) int {
		if n, ok := counts[top]; ok {
			return n
		}
		seen, stack := map[int64]bool{top: true}, []int64{top}
		for len(stack) > 0 {
			p := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for _, c := range children[p] {
				if !seen[c] {
					seen[c] = true
					stack = append(stack, c)
				}
			}
		}
		counts[top] = len(seen) - 1
		return len(seen) - 1
	}
	var out []Chain
	placed := map[int64]bool{}
	var walk func(id int64, depth int)
	walk = func(id int64, depth int) {
		i, ok := byID[id]
		if placed[id] || !ok {
			return
		}
		placed[id] = true
		out = append(out, Chain{i, depth, count(id)})
		// 더 많이 막고 있는 세션, 더 오래 기다린 세션부터
		kids := slices.Clone(children[id])
		slices.SortStableFunc(kids, func(a, b int64) int {
			return cmp.Or(count(b)-count(a), cmp.Compare(waited(byID[b]), waited(byID[a])), cmp.Compare(a, b))
		})
		for _, c := range kids {
			walk(c, depth+1)
		}
	}
	var heads []int64
	for i := range n {
		b := blockedBy(i)
		_, known := byID[b]
		if (b == 0 || !known || b == id(i)) && len(children[id(i)]) > 0 {
			heads = append(heads, id(i))
		}
	}
	slices.SortStableFunc(heads, func(a, b int64) int { return count(b) - count(a) })
	for _, h := range heads {
		walk(h, 0)
	}
	// 머리를 못 찾은 나머지 (순환 등)
	for i := range n {
		depth := 0
		if blockedBy(i) != 0 {
			depth = 1
		}
		walk(id(i), depth)
	}
	return out
}
