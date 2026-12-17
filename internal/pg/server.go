package pg

import (
	"strings"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

const (
	historySize = 1000
	waitSamples = 60 // W 모드 평균에 쓰는 표본 수
)

// Snapshot은 서버 상태와 모드별 데이터다. 해당 모드가 쓰지 않는(또는 캐시를 재사용한) 필드는 nil.
type Snapshot struct {
	mode       byte
	status     *grid.Doc
	sessions   []Session
	hasSession bool
	txns       []Txn
	hasTxns    bool
	repl       *ReplStatus
	tables     []TableRaw
	hasTables  bool
	queries    []QueryRaw
	hasQueries bool
	queriesErr string
	dbs        []DBRaw
	vacuum     []VacTable
	hasVacuum  bool
	settings   [][2]string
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
	tables       grid.Rater[int64, TableRaw]
	queries      grid.Rater[string, QueryRaw]
	queriesErr   string
	dbs          grid.Rater[int64, DBRaw]
	vacuum       []VacTable
	settings     [][2]string
	history      []grid.Row  // S 모드의 줄, 최신 항목이 앞
	waits        []*grid.Doc // 최신이 앞
	waitDts      []float64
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
	return g.host, strings.TrimSpace(g.role() + " " + g.version)
}

func (s *server) rates() *rates { return newRates(s.status, s.prev) }

func (s *server) Apply(snapshot core.Snapshot) {
	snap := snapshot.(*Snapshot)
	now := time.Now()
	s.prev, s.status = s.status, snap.status
	if r := s.rates(); r != nil {
		s.history = grid.PushFront(s.history, statusRow(now, r, newGauges(s.status)), historySize)
		s.waitDts = grid.PushFront(s.waitDts, r.dt, waitSamples-1)
	}
	w, _ := s.status.Get("waits").(*grid.Doc)
	s.waits = grid.PushFront(s.waits, w, waitSamples)
	if snap.hasSession {
		s.sessions = snap.sessions
	}
	if snap.hasTxns {
		s.txns = snap.txns
	}
	if snap.repl != nil {
		s.repl = snap.repl
	}
	if snap.hasVacuum {
		s.vacuum = snap.vacuum
	}
	if snap.settings != nil {
		s.settings = snap.settings
	}
	if snap.hasTables {
		s.tables.Apply(snap.tables, snap.taken, tableOrder)
	}
	if snap.dbs != nil {
		s.dbs.Apply(snap.dbs, snap.taken, dbOrder)
	}
	if snap.queriesErr != "" {
		s.queriesErr = snap.queriesErr
		s.queries.Reset()
	} else if snap.hasQueries {
		s.queriesErr = ""
		s.queries.Apply(snap.queries, snap.taken, queryOrder)
	}
	s.Updated, s.Err = now, ""
}
