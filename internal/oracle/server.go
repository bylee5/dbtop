package oracle

import (
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

const historySize = 1000

// Snapshot은 서버 상태와 모드별 데이터다. 해당 모드가 쓰지 않는(또는 캐시를 재사용한) 부분은
// has…가 false이거나 nil이다.
type Snapshot struct {
	mode       byte
	status     *grid.Doc
	sessions   []Session
	hasSession bool
	txns       []Txn
	hasTxns    bool
	repl       *ReplStatus
	files      []FileRaw
	hasFiles   bool
	queries    []SQLRaw
	hasQueries bool
	spaces     []Space
	hasSpaces  bool
	memory     *memory
	taken      time.Time
}

// memory는 B 모드가 상태 샘플 외에 쓰는 값이다.
type memory struct {
	sgastat, redo []*grid.Doc
	undo          *grid.Doc
}

func (s *Snapshot) Mode() byte    { return s.mode }
func (s *Snapshot) DropSessions() { s.sessions, s.hasSession = nil, false }

// server는 모니터링 중인 서버 하나에 대해 알고 있는 모든 것이다.
type server struct {
	core.BaseServer
	status, prev *grid.Doc
	sessions     []Session
	txns         []Txn
	repl         *ReplStatus
	files        grid.Rater[string, FileRaw]
	queries      grid.Rater[string, SQLRaw]
	spaces       []Space
	memory       *memory
	history      []grid.Row // S 모드의 줄, 최신 항목이 앞
}

func newServer(name string) core.Server {
	return &server{BaseServer: core.BaseServer{Name: name}}
}

func (s *server) ClearSessions() { s.sessions = nil }

func (s *server) Summary() (string, string) {
	if s.status == nil {
		return "", ""
	}
	g := newGauges(s.status)
	return g.instance, g.roleMode()
}

func (s *server) rates() *rates { return newRates(s.status, s.prev) }

func (s *server) Apply(snapshot core.Snapshot) {
	snap := snapshot.(*Snapshot)
	now := time.Now()
	s.prev, s.status = s.status, snap.status
	if r := s.rates(); r != nil {
		s.history = grid.PushFront(s.history, statusRow(now, r, newGauges(s.status)), historySize)
	}
	if snap.hasSession {
		s.sessions = snap.sessions
	}
	if snap.hasTxns {
		s.txns = snap.txns
	}
	if snap.repl != nil {
		s.repl = snap.repl
	}
	if snap.hasSpaces {
		s.spaces = snap.spaces
	}
	if snap.memory != nil {
		s.memory = snap.memory
	}
	if snap.hasFiles {
		s.files.Apply(snap.files, snap.taken, fileOrder)
	}
	if snap.hasQueries {
		s.queries.Apply(snap.queries, snap.taken, sqlOrder)
	}
	s.Updated, s.Err = now, ""
}
