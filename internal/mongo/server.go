package mongo

import (
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

const historySize = 1000

// Snapshot은 serverStatus와 모드별 데이터다. 해당 모드가 쓰지 않는 부분은 has…가 false이거나 nil이다.
type Snapshot struct {
	mode   byte
	status *grid.Doc
	ops    []Op
	hasOps bool
	repl   *ReplStatus
	top    []topRow
	hasTop bool
	dbs    []DBStat
	hasDBs bool
	taken  time.Time
}

func (s *Snapshot) Mode() byte    { return s.mode }
func (s *Snapshot) DropSessions() { s.ops, s.hasOps = nil, false }

// server는 모니터링 중인 서버 하나에 대해 알고 있는 모든 것이다.
type server struct {
	core.BaseServer
	status, prev *grid.Doc
	ops          []Op
	repl         *ReplStatus
	top          []topRow // 초당 값
	topPrev      []topRow // 누적값
	topAt        time.Time
	topReady     bool // 비교할 이전 표본이 있었는가
	dbs          []DBStat
	history      []grid.Row // S 모드의 줄, 최신 항목이 앞
}

func newServer(name string) core.Server { return &server{BaseServer: core.BaseServer{Name: name}} }

func (s *server) ClearSessions() { s.ops = nil }

func (s *server) Summary() (string, string) {
	if s.status == nil {
		return "", ""
	}
	g := newGauges(s.status)
	return g.host, g.roleText()
}

func (s *server) rates() *rates { return newRates(s.status, s.prev) }

func (s *server) Apply(snapshot core.Snapshot) {
	snap := snapshot.(*Snapshot)
	now := time.Now()
	s.prev, s.status = s.status, snap.status
	if r := s.rates(); r != nil {
		s.history = grid.PushFront(s.history, statusRow(now, r, newGauges(s.status)), historySize)
	}
	if snap.hasOps {
		s.ops = snap.ops
	}
	if snap.repl != nil {
		s.repl = snap.repl
	}
	if snap.hasDBs {
		s.dbs = snap.dbs
	}
	if snap.hasTop {
		if s.topReady = !s.topAt.IsZero(); s.topReady {
			s.top = topRates(snap.top, s.topPrev, snap.taken.Sub(s.topAt).Seconds())
		} else {
			s.top = topRates(snap.top, snap.top, 1)
		}
		s.topPrev, s.topAt = snap.top, snap.taken
	}
	s.Updated, s.Err = now, ""
}
