package mssql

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
	queries    []QueryRaw
	hasQueries bool
	dbs        []DBInfo
	hasDBs     bool
	clerks     []*grid.Doc
	hasClerks  bool
	taken      time.Time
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
	files        grid.Rater[[2]int64, FileRaw]
	queries      grid.Rater[string, QueryRaw]
	dbs          []DBInfo
	clerks       []*grid.Doc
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
	return g.host, g.roleAG()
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
	if snap.hasDBs {
		s.dbs = snap.dbs
	}
	if snap.hasClerks {
		s.clerks = snap.clerks
	}
	if snap.hasFiles {
		s.files.Apply(snap.files, snap.taken, fileOrder)
	}
	if snap.hasQueries {
		s.queries.Apply(snap.queries, snap.taken, queryOrder)
	}
	s.Updated, s.Err = now, ""
}
