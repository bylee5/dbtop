package mysql

import (
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

const historySize = 1000

// Snapshot은 서버 상태와 모드별 데이터다. 해당 모드가 쓰지 않는(또는 캐시를 재사용한) 부분은
// has…가 false이거나 nil이다.
type Snapshot struct {
	mode        byte
	status      *sample
	sessions    []Session
	hasSessions bool
	txns        []Txn
	hasTxns     bool
	deadlock    *Deadlock
	innodb      map[string]string // SHOW ENGINE INNODB STATUS 섹션
	waits       []Event
	hasWaits    bool
	files       []File
	hasFiles    bool
	digests     []Digest
	hasDigests  bool
	schemas     []Schema
	hasSchemas  bool
	err         string // 모드 데이터만 실패했을 때 (상태는 정상)
	taken       time.Time
}

func (s *Snapshot) Mode() byte    { return s.mode }
func (s *Snapshot) DropSessions() { s.sessions, s.hasSessions = nil, false }

// server는 모니터링 중인 서버 하나에 대해 알고 있는 모든 것이다.
type server struct {
	core.BaseServer
	status, prev *sample
	sessions     []Session
	txns         []Txn
	deadlock     *Deadlock
	innodb       map[string]string
	waits        grid.Rater[string, Event]
	files        grid.Rater[string, File]
	digests      grid.Rater[[2]string, Digest]
	schemas      []Schema
	history      []grid.Row // S 모드의 줄, 최신 항목이 앞
	modeErr      string     // errMode의 데이터를 읽지 못한 이유
	errMode      byte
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
	return g.host, g.roleText() + "  " + g.version
}

func (s *server) rates() *rates { return newRates(s.status, s.prev) }

func (s *server) Apply(snapshot core.Snapshot) {
	snap := snapshot.(*Snapshot)
	now := time.Now()
	s.prev, s.status = s.status, snap.status
	if r := s.rates(); r != nil {
		s.history = grid.PushFront(s.history, statusRow(now, r, newGauges(s.status)), historySize)
	}
	if snap.hasSessions {
		s.sessions = snap.sessions
	}
	if snap.hasTxns {
		s.txns = snap.txns
	}
	if snap.deadlock != nil {
		s.deadlock = snap.deadlock
	}
	if snap.innodb != nil {
		s.innodb = snap.innodb
	}
	if snap.hasWaits {
		s.waits.Apply(snap.waits, snap.taken, eventOrder)
	}
	if snap.hasFiles {
		s.files.Apply(snap.files, snap.taken, fileOrder)
	}
	if snap.hasDigests {
		s.digests.Apply(snap.digests, snap.taken, digestOrder)
	}
	if snap.hasSchemas {
		s.schemas = snap.schemas
	}
	s.modeErr, s.errMode = snap.err, snap.mode
	s.Updated, s.Err = now, ""
}
