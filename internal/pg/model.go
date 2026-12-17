// Package pg는 postgresqltop의 PostgreSQL 전용 부분이다.
package pg

import (
	"cmp"
	"fmt"
	"strings"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

const AppName = "postgresqltop"

// 화면 모드. innotop과 똑같이 대문자 키로 선택한다.
const (
	Queries      = 'Q' // 실행 중인 쿼리 (pg_stat_activity)
	Transactions = 'T' // 열린 트랜잭션 (idle in transaction, prepared 포함)
	Locks        = 'L' // 블로킹 체인과 락 대기
	Waits        = 'W' // 대기 이벤트 표본 (wait_event)
	Status       = 'S' // 갱신마다 주요 지표를 한 줄씩
	Buffers      = 'B' // 버퍼 / 체크포인트 / WAL
	Replication  = 'R' // 스트리밍 복제, 슬롯
	IO           = 'I' // 테이블별 I/O와 활동
	Statements   = 'P' // pg_stat_statements 상위 쿼리
	Databases    = 'D' // 데이터베이스 크기·트랜잭션·XID 나이
	Vacuum       = 'V' // vacuum 진행, dead tuple, wraparound
	Overview     = 'A' // 모든 서버를 한 줄씩 요약
)

// 경과 시간은 모두 SQL에서 서버 시계로 계산해 초 단위 숫자로 받는다.
func optSecs(d *grid.Doc, key string) *float64 {
	v := d.OptNum(key)
	if v != nil && *v < 0 {
		*v = 0
	}
	return v
}

func queryText(d *grid.Doc) string { return grid.Truncate(grid.OneLine(d.Str("query")), 2000) }

func waitName(d *grid.Doc) string {
	typ, ev := d.Str("wait_event_type"), d.Str("wait_event")
	if typ != "" && ev != "" {
		return typ + ":" + ev
	}
	return typ + ev
}

func isClient(backendType string) bool { return backendType == "" || backendType == "client backend" }

// Session은 pg_stat_activity의 백엔드 하나다.
type Session struct {
	PID         int64
	State       string // active / idle / idle in transaction / … (백그라운드 프로세스는 "")
	Active      bool
	Secs        float64 // 실행 중이면 쿼리 경과 시간, 아니면 상태가 바뀐 뒤 경과 시간
	XactSecs    *float64
	BackendType string
	DB, User    string
	App, Client string
	Wait        string
	Blockers    []int64
	LockType    string
	LockMode    string
	LockTarget  string
	Text        string
	Raw         *grid.Doc
}

func newSession(d *grid.Doc) Session {
	s := Session{
		PID: int64(d.Num("pid")), State: d.Str("state"), XactSecs: optSecs(d, "xact_secs"),
		BackendType: d.Str("backend_type"), DB: d.Str("datname"), User: d.Str("usename"),
		App: d.Str("application_name"), Client: d.Str("client_addr"), Wait: waitName(d),
		LockType: d.Str("lock_type"), LockMode: d.Str("lock_mode"), LockTarget: d.Str("lock_target"),
		Text: queryText(d), Raw: d,
	}
	s.Active = s.State == "active"
	if s.Active {
		s.Secs = grid.OrZero(optSecs(d, "query_secs"))
	} else {
		s.Secs = grid.OrZero(optSecs(d, "state_secs"))
	}
	if s.Client == "" {
		s.Client = d.Str("client_hostname")
	}
	if p := d.OptNum("client_port"); s.Client == "" && p != nil && *p == -1 {
		s.Client = "local"
	}
	ids, _ := d.Get("blockers").([]int64)
	for _, id := range ids {
		if id != 0 { // 0 = prepared 트랜잭션
			s.Blockers = append(s.Blockers, id)
		}
	}
	return s
}

func (s *Session) blockedBy() int64 {
	if len(s.Blockers) > 0 {
		return s.Blockers[0]
	}
	return 0
}

// isBackground는 사용자 작업이 아닌 항목(idle 세션, 백그라운드 프로세스, 다른 postgresqltop)이다.
// innotop이 Sleep 스레드를 숨기듯 기본으로 숨긴다. idle in transaction은 보여 준다.
func (s *Session) isBackground() bool {
	return s.App == AppName || !isClient(s.BackendType) ||
		s.State == "" || s.State == "idle" || s.State == "disabled"
}

func blockingChains(ss []Session) []core.Chain {
	return core.BlockingChains(len(ss), func(i int) int64 { return ss[i].PID },
		func(i int) int64 { return ss[i].blockedBy() }, func(i int) float64 { return ss[i].Secs })
}

// Txn은 열린 트랜잭션 하나다.
type Txn struct {
	PID         int64
	State       string
	Prepared    bool // 2PC (PREPARE TRANSACTION)로 남아 있는 트랜잭션
	GID         string
	OpenSecs    float64
	IdleSecs    *float64 // idle in transaction이면 마지막 쿼리 이후 경과 시간
	XID         string
	XminAge     *float64
	BackendType string
	DB, User    string
	App, Client string
	Wait, Text  string
	Raw         *grid.Doc
}

func newTxn(d *grid.Doc) Txn {
	t := Txn{
		PID: int64(d.Num("pid")), State: d.Str("state"), Prepared: d.Bool("prepared"), GID: d.Str("gid"),
		OpenSecs: grid.OrZero(optSecs(d, "xact_secs")), XID: d.Str("backend_xid"), XminAge: d.OptNum("xmin_age"),
		BackendType: d.Str("backend_type"), DB: d.Str("datname"), User: d.Str("usename"),
		App: d.Str("application_name"), Client: d.Str("client_addr"), Wait: waitName(d),
		Text: queryText(d), Raw: d,
	}
	if t.idle() {
		t.IdleSecs = optSecs(d, "state_secs")
	}
	return t
}

func (t *Txn) idle() bool { return strings.HasPrefix(t.State, "idle in transaction") }

var tableCounters = []string{
	"seq_scan", "seq_tup_read", "idx_scan", "idx_tup_fetch", "n_tup_ins", "n_tup_upd",
	"n_tup_del", "n_tup_hot_upd", "heap_blks_read", "heap_blks_hit", "idx_blks_read",
	"idx_blks_hit", "toast_blks_read", "toast_blks_hit",
}

// TableRaw는 pg_stat_user_tables + pg_statio_user_tables의 테이블 하나다.
type TableRaw struct {
	relid      int64
	Name       string
	Live, Dead float64
	c          grid.Counters
	Raw        *grid.Doc
}

func newTable(d *grid.Doc) TableRaw {
	return TableRaw{int64(d.Num("relid")), d.Str("name"), d.Num("n_live_tup"), d.Num("n_dead_tup"),
		grid.ReadCounters(d, tableCounters), d}
}
func (t TableRaw) Key() int64              { return t.relid }
func (t TableRaw) Counters() grid.Counters { return t.c }

type tableRate = grid.Rated[TableRaw]

func blksRead(t tableRate) float64 {
	return t.R["heap_blks_read"] + t.R["idx_blks_read"] + t.R["toast_blks_read"]
}
func blksHit(t tableRate) float64 {
	return t.R["heap_blks_hit"] + t.R["idx_blks_hit"] + t.R["toast_blks_hit"]
}
func tableActivity(t tableRate) float64 {
	return t.R["seq_tup_read"] + t.R["idx_tup_fetch"] + t.R["n_tup_ins"] + t.R["n_tup_upd"] +
		t.R["n_tup_del"] + blksRead(t) + blksHit(t)
}
func tableOrder(a, b tableRate) int {
	return cmp.Or(cmp.Compare(tableActivity(b), tableActivity(a)), cmp.Compare(a.Row.Name, b.Row.Name))
}

var queryCounters = []string{"calls", "total_ms", "rows", "shared_blks_hit", "shared_blks_read", "temp_blks_written"}

// QueryRaw는 pg_stat_statements의 (db, user, queryid) 하나다.
type QueryRaw struct {
	id             string
	c              grid.Counters
	DB, User, Text string
	Raw            *grid.Doc
}

func newQuery(d *grid.Doc) QueryRaw {
	return QueryRaw{fmt.Sprintf("%s/%s/%s", d.Str("dbid"), d.Str("userid"), d.Str("queryid")),
		grid.ReadCounters(d, queryCounters), d.Str("datname"), d.Str("rolname"), queryText(d), d}
}
func (q QueryRaw) Key() string             { return q.id }
func (q QueryRaw) Counters() grid.Counters { return q.c }

func queryOrder(a, b grid.Rated[QueryRaw]) int {
	return cmp.Or(cmp.Compare(b.R["total_ms"], a.R["total_ms"]), cmp.Compare(b.Row.c["total_ms"], a.Row.c["total_ms"]))
}

var dbCounters = []string{
	"xact_commit", "xact_rollback", "blks_read", "blks_hit", "tup_returned", "tup_fetched",
	"tup_inserted", "tup_updated", "tup_deleted", "temp_files", "temp_bytes", "deadlocks", "conflicts",
}

type DBRaw struct {
	oid       int64
	Name      string
	Backends  float64
	ConnLimit int64
	AllowConn bool
	Template  bool
	Size      *float64
	XidAge    float64
	c         grid.Counters
	Raw       *grid.Doc
}

func newDB(d *grid.Doc) DBRaw {
	allow, ok := d.Get("datallowconn").(bool)
	return DBRaw{int64(d.Num("oid")), d.Str("datname"), d.Num("numbackends"), int64(d.Num("datconnlimit")),
		allow || !ok, d.Bool("datistemplate"), d.OptNum("size"), d.Num("xid_age"), grid.ReadCounters(d, dbCounters), d}
}
func (d DBRaw) Key() int64              { return d.oid }
func (d DBRaw) Counters() grid.Counters { return d.c }

func dbOrder(a, b grid.Rated[DBRaw]) int {
	return cmp.Or(cmp.Compare(grid.OrZero(b.Row.Size), grid.OrZero(a.Row.Size)), cmp.Compare(a.Row.Name, b.Row.Name))
}

// --- 복제, vacuum ---

// ReplRow는 복제 화면의 한 줄: 하위 복제본(replica), 복제 슬롯(slot), WAL 수신기(receiver).
type ReplRow struct {
	Kind, Name, Addr, State, Sync string
	Sent, Write, Flush, Replay    *float64 // 현재 WAL 위치보다 뒤처진 바이트
	WriteLag, ReplayLag           *float64 // 초
	Retained                      *float64 // 슬롯이 붙잡고 있는 WAL 바이트
	Active                        bool
	Raw                           *grid.Doc
}

func newReplRow(kind string, d *grid.Doc) ReplRow {
	active, ok := d.Get("active").(bool)
	return ReplRow{
		Kind: kind, Name: d.Str("name"), Addr: d.Str("addr"), State: d.Str("state"), Sync: d.Str("sync"),
		Sent: d.OptNum("sent_bytes"), Write: d.OptNum("write_bytes"), Flush: d.OptNum("flush_bytes"),
		Replay: d.OptNum("replay_bytes"), WriteLag: d.OptNum("write_lag"), ReplayLag: d.OptNum("replay_lag"),
		Retained: d.OptNum("retained"), Active: active || !ok, Raw: d,
	}
}

type ReplStatus struct {
	Role string // primary / standby
	Rows []ReplRow
	Err  string
}

// VacTable은 V 모드의 테이블 하나다.
type VacTable struct {
	Name                    string
	Live, Dead, Mod         float64
	Size                    *float64
	XidAge                  float64
	LastVacuum, LastAnalyze *float64 // 초 전 (수동, 자동 중 최근)
	AutovacuumCount         float64
	PID                     int64
	Phase                   string
	Pct                     float64
	Secs                    *float64
	Auto                    bool
	Raw                     *grid.Doc
}

func newVacTable(d *grid.Doc) VacTable {
	latest := func(a, b string) *float64 {
		x, y := optSecs(d, a), optSecs(d, b)
		if x == nil || (y != nil && *y < *x) {
			return y
		}
		return x
	}
	return VacTable{
		Name: d.Str("name"), Live: d.Num("n_live_tup"), Dead: d.Num("n_dead_tup"),
		Mod: d.Num("n_mod_since_analyze"), Size: d.OptNum("size"), XidAge: d.Num("xid_age"),
		LastVacuum:      latest("last_vacuum_secs", "last_autovacuum_secs"),
		LastAnalyze:     latest("last_analyze_secs", "last_autoanalyze_secs"),
		AutovacuumCount: d.Num("autovacuum_count"), PID: int64(d.Num("vac_pid")), Phase: d.Str("phase"),
		Pct: grid.Pct(d.Num("heap_blks_scanned"), d.Num("heap_blks_total")), Secs: optSecs(d, "vac_secs"),
		Auto: d.Str("vac_backend") == "autovacuum worker", Raw: d,
	}
}

func (v *VacTable) deadPct() float64 { return grid.Pct(v.Dead, v.Live+v.Dead) }
