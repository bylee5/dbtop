package core

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"
)

func sleep(ctx context.Context, secs float64) error {
	t := time.NewTimer(Seconds(secs))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

const stamp = "2006-01-02 15:04:05"

// RunBatch는 innotop의 비대화형 모드: 첫 서버의 탭 구분 출력을 count회 반복한다 (0 = 무한).
func RunBatch(ctx context.Context, out io.Writer, a *App, c Collector, count int) error {
	sample := func() error {
		snap, err := c.Collect(ctx, a.Mode, a.ShowIdle)
		if err == nil {
			a.Cur().Apply(snap)
		}
		return err
	}
	wait := a.Spec.SampleWait(a.Mode, a.Interval)
	// 초당 값을 쓰는 모드는 기준 표본이 먼저 필요하다.
	if a.Spec.Baseline(a.Mode) {
		if err := sample(); err != nil {
			return err
		}
		if err := sleep(ctx, wait); err != nil {
			return err
		}
	}
	for i := 0; ; {
		if err := sample(); err != nil {
			return err
		}
		t, text := a.Table(), ""
		if a.Mode == a.Spec.Status {
			// vmstat 스타일: 헤더는 한 번만, 이후 표본마다 한 줄.
			t.Rows = t.Rows[:min(1, len(t.Rows))]
			text = t.TSV(i == 0)
		} else {
			if i > 0 {
				text = "\n"
			}
			text += fmt.Sprintf("# %s %s — %s\n", time.Now().Format(stamp), a.Cur().Base().Name, t.Title) + t.TSV(true)
		}
		if _, err := io.WriteString(out, text); err != nil {
			return err
		}
		if i++; count > 0 && i >= count {
			return nil
		}
		if err := sleep(ctx, wait); err != nil {
			return err
		}
	}
}

// RunBatchOverview는 모든 서버를 동시에 수집해 서버마다 한 줄씩 출력한다.
// 응답하지 않는 서버는 DOWN으로 나온다.
func RunBatchOverview(ctx context.Context, out io.Writer, a *App, cs []Collector, count int) error {
	sample := func() {
		type result struct {
			snap Snapshot
			err  error
		}
		res := make([]result, len(cs))
		Parallel(len(cs), func(i int) {
			res[i].snap, res[i].err = cs[i].Collect(ctx, a.Spec.Overview, false)
		})
		for i, r := range res {
			if r.err != nil {
				a.Servers[i].Base().Err = r.err.Error()
			} else {
				a.Servers[i].Apply(r.snap)
			}
		}
	}
	sample() // 초당 값의 기준 표본
	for i := 0; ; {
		if err := sleep(ctx, a.Interval); err != nil {
			return err
		}
		sample()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		text := ""
		if i > 0 {
			text = "\n"
		}
		text += fmt.Sprintf("# %s — %s\n", time.Now().Format(stamp), a.Spec.OverviewHeader(a.Servers)[0]) + a.Table().TSV(true)
		if _, err := io.WriteString(out, text); err != nil {
			return err
		}
		if i++; count > 0 && i >= count {
			return nil
		}
	}
}

// Parallel은 f(0..n-1)을 동시에(최대 32개) 실행하고 모두 끝나기를 기다린다.
func Parallel(n int, f func(i int)) {
	var wg sync.WaitGroup
	sem := make(chan struct{}, 32)
	for i := range n {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			f(i)
		}()
	}
	wg.Wait()
}
