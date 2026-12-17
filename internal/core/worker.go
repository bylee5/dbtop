// Package core는 *top 도구들이 함께 쓰는 부분이다: 키보드 처리, 화면 렌더링,
// 서버별 백그라운드 수집, batch 출력, 설정 파일과 비밀번호.
// 데이터베이스별 코드는 Spec과 Collector, Server를 구현해 여기에 끼운다.
package core

import (
	. "dbtop/internal/grid" // 테이블과 포맷 함수를 짧게 쓴다

	"context"
	"fmt"
	"math"
	"sync"
	"time"
)

// Snapshot은 수집 한 번의 결과다. 내용은 Server 구현만 안다.
type Snapshot interface {
	Mode() byte
	// DropSessions는 모드마다 다르게 걸러지는 세션 목록을 버린다.
	DropSessions()
}

// Collector는 서버 하나에 대한 연결과 수집. 한 번에 한 고루틴만 사용한다.
type Collector interface {
	// Ping은 접속해서 기본 상태를 읽을 수 있는지 본다.
	Ping(ctx context.Context) error
	Collect(ctx context.Context, mode byte, showIdle bool) (Snapshot, error)
	Kill(ctx context.Context, t KillTarget) (string, error)
	Close()
}

// Settings는 백그라운드 수집이 해야 할 일. UI가 갱신한다.
type Settings struct {
	Server   int
	Mode     byte
	Interval float64
	Paused   bool
	ShowIdle bool
}

// 수집 고루틴에 보내는 명령.
type (
	Refresh struct{}
	Kill    struct {
		Server int
		Target KillTarget
	}
)

// 수집 고루틴이 UI로 보내는 메시지.
type (
	SnapshotMsg struct {
		Server int
		Snap   Snapshot
	}
	ErrorMsg struct {
		Server int
		Err    string
	}
	InfoMsg struct{ Text string }
)

const (
	backgroundInterval = 5.0  // 화면에 띄우지 않은 서버의 최소 수집 주기(초)
	maxBackoff         = 30.0 // 실패가 이어질 때 재시도 간격의 상한(초)
)

// Plan은 서버 index가 이번에 수집할 모드와 다음 수집까지 기다릴 시간(초)이다.
//
//   - 화면에 띄운 서버: 현재 모드 전체 수집, 갱신 주기마다
//   - 전체 요약 모드: 모든 서버가 상태만, 갱신 주기마다
//   - 그 밖의 서버: 상태만, 최소 5초마다
//
// 실패가 이어지면 화면에 띄운 서버가 아닌 한 간격을 두 배씩 늘린다 (최대 30초).
func Plan(spec *Spec, s Settings, index, failures int) (byte, float64) {
	var mode byte
	var wait float64
	switch {
	case s.Mode == spec.Overview:
		mode, wait = spec.Overview, s.Interval
	case index == s.Server:
		return s.Mode, s.Interval
	default:
		mode, wait = spec.Background, max(s.Interval, backgroundInterval)
	}
	if failures > 0 {
		wait = min(maxBackoff, wait*math.Pow(2, float64(min(failures-1, 5))))
	}
	return mode, wait
}

type serverWorker struct {
	index    int
	c        Collector
	wake     chan struct{}
	commands chan any
}

func (w *serverWorker) poke() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Worker는 서버마다 수집 고루틴을 하나씩 돌린다. 느린 서버나 죽은 서버가 있어도
// 키 입력과 다른 서버의 갱신이 막히지 않는다.
type Worker struct {
	spec    *Spec
	ctx     context.Context
	cancel  context.CancelFunc
	out     chan any
	servers []*serverWorker
	wg      sync.WaitGroup

	mu       sync.Mutex
	settings Settings
}

func StartWorker(ctx context.Context, spec *Spec, cs []Collector, s Settings) *Worker {
	ctx, cancel := context.WithCancel(ctx)
	w := &Worker{spec: spec, ctx: ctx, cancel: cancel, settings: s, out: make(chan any, 64)}
	for i, c := range cs {
		w.servers = append(w.servers, &serverWorker{i, c, make(chan struct{}, 1), make(chan any, 64)})
	}
	for _, sw := range w.servers {
		w.wg.Add(1)
		go w.run(sw)
	}
	return w
}

func (w *Worker) Messages() <-chan any { return w.out }

func (w *Worker) send(m any) {
	select {
	case w.out <- m:
	case <-w.ctx.Done():
	}
}

// collect는 예기치 못한 패닉도 오류로 바꿔 고루틴이 살아 있게 한다.
func (w *Worker) collect(sw *serverWorker, mode byte, idle bool) (snap Snapshot, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("internal error: %v", r)
		}
	}()
	return sw.c.Collect(w.ctx, mode, idle)
}

func (w *Worker) run(sw *serverWorker) {
	defer w.wg.Done()
	defer sw.c.Close()
	failures := 0
	for w.ctx.Err() == nil {
		s := w.Settings()
		mode, wait := Plan(w.spec, s, sw.index, failures)
		if !s.Paused {
			snap, err := w.collect(sw, mode, s.ShowIdle)
			if err != nil {
				failures++
				w.send(ErrorMsg{sw.index, err.Error()})
			} else {
				failures = 0
				w.send(SnapshotMsg{sw.index, snap})
			}
			_, wait = Plan(w.spec, s, sw.index, failures)
		}
		timer := time.NewTimer(Seconds(wait))
		select {
		case <-w.ctx.Done():
		case <-sw.wake:
		case <-timer.C:
		}
		timer.Stop()
		for more := true; more; {
			select {
			case cmd := <-sw.commands:
				if k, ok := cmd.(Kill); ok {
					text, err := sw.c.Kill(w.ctx, k.Target)
					if err != nil {
						text = "kill failed: " + err.Error()
					}
					w.send(InfoMsg{text})
				} else { // Refresh: 깨어난 것만으로 충분하다
					failures = 0
				}
			default:
				more = false
			}
		}
	}
}

func (w *Worker) Settings() Settings {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.settings
}

func (w *Worker) Update(s Settings) {
	w.mu.Lock()
	w.settings = s
	w.mu.Unlock()
	for _, sw := range w.servers {
		sw.poke()
	}
}

func (w *Worker) Command(cmd any) {
	s := w.Settings()
	targets := w.servers
	if k, ok := cmd.(Kill); ok {
		targets = w.servers[k.Server : k.Server+1]
	} else if s.Mode != w.spec.Overview {
		targets = w.servers[s.Server : s.Server+1]
	}
	for _, sw := range targets {
		select {
		case sw.commands <- cmd:
		default: // 밀린 명령이 너무 많으면 버린다
		}
		sw.poke()
	}
}

// Stop은 수집을 취소하고 연결이 닫히기를 잠시 기다린다.
func (w *Worker) Stop() {
	w.cancel()
	done := make(chan struct{})
	go func() { w.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func Seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }
