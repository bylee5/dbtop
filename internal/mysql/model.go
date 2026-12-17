// Package mysql은 mysqltop의 MySQL / MariaDB 전용 부분이다.
package mysql

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

const AppName = "mysqltop"

// 화면 모드. innotop과 똑같이 대문자 키로 선택한다.
const (
	Queries      = 'Q' // 프로세스 목록
	Transactions = 'T' // InnoDB 트랜잭션 (idle in transaction 포함)
	Locks        = 'L' // 락 대기 체인 (InnoDB 행 락 + 메타데이터 락)
	Deadlocks    = 'D' // 마지막 교착 상태 (SHOW ENGINE INNODB STATUS)
	Commands     = 'C' // Com_* 초당 실행 수
	Waits        = 'W' // performance_schema 대기 이벤트별 초당 대기 시간
	Status       = 'S' // 갱신마다 주요 지표를 한 줄씩
	Buffers      = 'B' // InnoDB 버퍼 풀 / 로그 / 행 작업
	IO           = 'I' // 파일별 I/O (file_summary_by_instance)
	Replication  = 'R' // 복제 채널 · Group Replication
	Digests      = 'P' // 상위 쿼리 (events_statements_summary_by_digest)
	Schemas      = 'O' // 스키마별 테이블 수와 크기
	Users        = 'U' // 사용자별 연결 요약
	Overview     = 'A' // 모든 서버를 한 줄씩 요약
)

// secsBetween은 시각이 없거나 거꾸로면 0이다.
func secsBetween(later, earlier time.Time) float64 {
	if later.IsZero() || earlier.IsZero() {
		return 0
	}
	return max(0, later.Sub(earlier).Seconds())
}

func statement(text string) string { return grid.Truncate(grid.OneLine(text), 2000) }

// clientHost는 processlist의 Host에서 포트를 뗀다: "10.0.0.5:51234" → "10.0.0.5".
func clientHost(host string) string {
	if strings.HasPrefix(host, "[") {
		h, _, _ := strings.Cut(host, "]")
		return h + "]"
	}
	if h, _, ok := strings.Cut(host, ":"); ok && strings.Count(host, ":") == 1 {
		return h
	}
	return host
}

// --- 세션 (Q, L, U 모드) ---

// Session은 processlist의 스레드 하나다 (있으면 InnoDB 트랜잭션, 락 대기 정보도).
type Session struct {
	ID                       int64
	User, Host, DB           string
	Command, State, Info     string
	Secs                     float64
	TrxSecs                  *float64 // 열린 InnoDB 트랜잭션의 경과 시간
	TrxState                 string
	RowsLocked, RowsModified float64

	// 락 대기 (L 모드)
	BlockedBy int64
	Blockers  []int64
	WaitSecs  float64
	LockKind  string // "row" | "MDL"
	LockMode  string
	Object    string // db.table (index)
	LockData  string

	Raw *grid.Doc
}

func newSession(row *grid.Doc) Session {
	d := row.Lower()
	secs := d.Num("time")
	if ms := d.OptNum("time_ms"); ms != nil { // MariaDB는 소수점까지 준다
		secs = *ms / 1000
	}
	return Session{
		ID: int64(d.Num("id")), User: d.Str("user"), Host: d.Str("host"), DB: d.Str("db"), Command: d.Str("command"),
		State: d.Str("state"), Info: statement(d.Str("info")), Secs: max(0, secs), Raw: row,
	}
}

func (s *Session) active() bool {
	switch s.Command {
	case "Sleep", "Daemon", "Binlog Dump", "Binlog Dump GTID", "Connect", "Killed", "Register Slave":
		return false
	}
	return true
}

func isSystemUser(user string) bool { return user == "system user" || user == "event_scheduler" }

// isBackground는 사용자 작업이 아닌 스레드(Sleep, 복제·시스템 스레드 등)다. 기본으로 숨긴다.
func (s *Session) isBackground() bool {
	return isSystemUser(s.User) || s.User == "system_user" || !s.active()
}

// LockWait은 대기 중인 스레드 → 막고 있는 스레드 한 쌍이다.
type LockWait struct {
	Waiting, Blocking int64
	Kind, Mode        string
	Object, Data      string
	WaitSecs          float64
	BlockerWaiting    bool // 막는 쪽도 다른 락을 기다리는 중 (락을 가진 쪽이 아니라 대기열 앞사람)
}

func newLockWait(row *grid.Doc) LockWait {
	d := row.Lower()
	schema, table := d.Str("object_schema"), d.Str("object_name")
	if schema == "" { // 5.7의 innodb_locks.lock_table은 "`db`.`t`" 형태
		if s, t, ok := strings.Cut(table, "."); ok {
			schema, table = s, t
		}
	}
	obj := strings.ReplaceAll(table, "`", "")
	if schema = strings.ReplaceAll(schema, "`", ""); schema != "" {
		obj = schema + "." + obj
	}
	if idx := d.Str("index_name"); idx != "" {
		obj += " (" + idx + ")"
	}
	return LockWait{
		Waiting: int64(d.Num("waiting_thread")), Blocking: int64(d.Num("blocking_thread")), Kind: "row",
		Mode: d.Str("lock_mode"), Object: obj, Data: d.Str("lock_data"), WaitSecs: d.Num("wait_secs"),
		BlockerWaiting: d.Str("blocking_state") == "LOCK WAIT",
	}
}

// attachWaits는 락 대기 정보를 세션에 붙인다. 막는 스레드가 여럿이면(InnoDB는 같은 행을 먼저
// 기다리는 스레드도 '막는 쪽'으로 보고한다) 락을 실제로 가진 스레드, 그중 가장 오래 일한 스레드를
// BlockedBy로 고르고 나머지는 Blockers에 남긴다.
func attachWaits(sessions []Session, waits []LockWait) {
	byID := map[int64]*Session{}
	for i := range sessions {
		byID[sessions[i].ID] = &sessions[i]
	}
	perWaiter := map[int64][]LockWait{}
	for _, w := range waits {
		if w.Waiting != 0 && w.Blocking != 0 && w.Waiting != w.Blocking {
			perWaiter[w.Waiting] = append(perWaiter[w.Waiting], w)
		}
	}
	// 작을수록 먼저: 행 락, 락을 가진 쪽, 오래 실행했거나 트랜잭션을 오래 연 스레드
	score := func(w LockWait) (kind, waiting, age float64) {
		if w.Kind != "row" {
			kind = 1
		}
		b := byID[w.Blocking]
		if w.BlockerWaiting || b != nil && b.TrxState == "LOCK WAIT" {
			waiting = 1
		}
		if b != nil {
			age = -cmp.Or(grid.OrZero(b.TrxSecs), b.Secs)
		}
		return kind, waiting, age
	}
	for id, ws := range perWaiter {
		s := byID[id]
		if s == nil {
			continue
		}
		slices.SortStableFunc(ws, func(a, b LockWait) int {
			k1, w1, a1 := score(a)
			k2, w2, a2 := score(b)
			return cmp.Or(cmp.Compare(k1, k2), cmp.Compare(w1, w2), cmp.Compare(a1, a2))
		})
		first := ws[0]
		s.BlockedBy, s.LockKind, s.LockMode, s.Object, s.LockData = first.Blocking, first.Kind, first.Mode, first.Object, first.Data
		for _, w := range ws {
			s.WaitSecs = max(s.WaitSecs, w.WaitSecs)
			if !slices.Contains(s.Blockers, w.Blocking) {
				s.Blockers = append(s.Blockers, w.Blocking)
			}
		}
	}
}

func blockingChains(ss []Session) []core.Chain {
	return core.BlockingChains(len(ss), func(i int) int64 { return ss[i].ID },
		func(i int) int64 { return ss[i].BlockedBy }, func(i int) float64 { return ss[i].WaitSecs })
}

// --- 메타데이터 락 호환성 (mdl.cc의 행렬) ---

var mdlTypes = []string{"SHARED", "SHARED_HIGH_PRIO", "SHARED_READ", "SHARED_WRITE", "SHARED_WRITE_LOW_PRIO",
	"SHARED_UPGRADABLE", "SHARED_READ_ONLY", "SHARED_NO_WRITE", "SHARED_NO_READ_WRITE", "EXCLUSIVE"}

// 행 = 요청, 열 = 다른 락 (둘 다 mdlTypes 순서). "+"면 함께 가질 수 있다.
var (
	mdlGranted = []string{ // 이미 부여된 락
		"+++++++++-", // S
		"+++++++++-", // SH
		"++++++++--", // SR
		"++++++----", // SW
		"++++++----", // SWLP
		"+++++-+---", // SU
		"+++--+++--", // SRO
		"+++---+---", // SNW
		"++--------", // SNRW
		"----------", // X
	}
	mdlPending = []string{ // 먼저 기다리는 락: "-"면 그쪽이 끝나야 부여된다
		"+++++++++-",
		"++++++++++",
		"++++++++--",
		"+++++++---",
		"++++++----",
		"+++++++++-",
		"+++-+++---",
		"+++++++++-",
		"+++++++++-",
		"++++++++++",
	}
)

// mdlCompatible: 모르는 종류와 IX(스키마·전역 범위 락에만 쓰인다)는 호환으로 본다.
func mdlCompatible(table []string, req, other string) bool {
	r, o := slices.Index(mdlTypes, req), slices.Index(mdlTypes, other)
	return r < 0 || o < 0 || table[r][o] == '+'
}

// mdlWaits는 metadata_locks 행(같은 테이블에 대기 중인 락이 있는 것만)을 대기 쌍으로 바꾼다.
// 대기 중인 요청은 호환되지 않는 부여된 락, 그리고 우선순위가 앞선(호환되지 않는) 다른 대기
// 요청에 막힌다. 예: 오래 열린 SELECT 트랜잭션 ← ALTER TABLE(X 대기) ← 새로 들어온 SELECT들(SR 대기).
func mdlWaits(rows []*grid.Doc) []LockWait {
	var out []LockWait
	table := func(d *grid.Doc) [2]string { return [2]string{d.Str("object_schema"), d.Str("object_name")} }
	for _, w := range rows {
		if w.Str("lock_status") != "PENDING" {
			continue
		}
		id, obj := int64(w.Num("processlist_id")), table(w)
		for _, o := range rows {
			other, status := int64(o.Num("processlist_id")), o.Str("lock_status")
			if other == 0 || other == id || table(o) != obj {
				continue
			}
			if status == "GRANTED" && !mdlCompatible(mdlGranted, w.Str("lock_type"), o.Str("lock_type")) ||
				status == "PENDING" && !mdlCompatible(mdlPending, w.Str("lock_type"), o.Str("lock_type")) {
				out = append(out, LockWait{
					Waiting: id, Blocking: other, Kind: "MDL", Mode: w.Str("lock_type"),
					Object: strings.TrimPrefix(obj[0]+"."+obj[1], "."), WaitSecs: w.Num("wait_secs"),
					Data: "held: " + o.Str("lock_type") + " (" + strings.ToLower(status) + ")",
				})
			}
		}
	}
	return out
}

// --- InnoDB 트랜잭션 (T 모드) ---

type Txn struct {
	ID                                    string
	Thread                                int64
	State                                 string // RUNNING / LOCK WAIT / ROLLING BACK / COMMITTING
	Idle                                  bool   // 세션은 Sleep 중인데 트랜잭션은 열려 있음
	OpenSecs, IdleSecs, WaitSecs          float64
	RowsLocked, RowsModified, TablesInUse float64
	Isolation, User, Host, DB, Text       string
	Raw                                   *grid.Doc
}

func newTxn(row *grid.Doc) Txn {
	d := row.Lower()
	now := d.Time("now")
	t := Txn{
		ID: d.Str("trx_id"), Thread: int64(d.Num("trx_mysql_thread_id")), State: d.Str("trx_state"), Idle: d.Str("command") == "Sleep",
		OpenSecs: secsBetween(now, d.Time("trx_started")), RowsLocked: d.Num("trx_rows_locked"), RowsModified: d.Num("trx_rows_modified"),
		TablesInUse: d.Num("trx_tables_locked"), Isolation: strings.ToLower(d.Str("trx_isolation_level")), User: d.Str("user"),
		Host: d.Str("host"), DB: d.Str("db"), Text: statement(cmp.Or(d.Str("trx_query"), d.Str("info"))), Raw: row,
	}
	if t.Idle {
		t.IdleSecs = d.Num("time")
	}
	if t.State == "LOCK WAIT" {
		t.WaitSecs = secsBetween(now, d.Time("trx_wait_started"))
	}
	return t
}

// --- 대기 이벤트, 파일 I/O, 상위 쿼리 (W, I, P 모드) ---

const psPerMs = 1e9 // performance_schema의 시간은 피코초다

// Event는 performance_schema의 대기 이벤트 하나의 누적값이다.
type Event struct {
	Name string
	c    grid.Counters
}

var eventCounters = []string{"count_star", "sum_timer_wait"}

func newEvent(row *grid.Doc) Event {
	d := row.Lower()
	return Event{d.Str("event_name"), grid.ReadCounters(d, eventCounters)}
}
func (e Event) Key() string             { return e.Name }
func (e Event) Counters() grid.Counters { return e.c }

func eventOrder(a, b grid.Rated[Event]) int {
	return cmp.Or(cmp.Compare(b.R["sum_timer_wait"], a.R["sum_timer_wait"]), cmp.Compare(b.Row.c["sum_timer_wait"], a.Row.c["sum_timer_wait"]))
}

// waitCategory: "wait/io/file/innodb/innodb_data_file" → "io/file".
func waitCategory(name string) string {
	p := strings.Split(name, "/")
	if len(p) < 3 || p[0] != "wait" {
		return p[0]
	}
	switch p[1] {
	case "io", "synch", "lock":
		return p[1] + "/" + p[2]
	}
	return p[1]
}

// File은 file_summary_by_instance의 파일 하나의 누적값이다.
type File struct {
	Path, Event string
	c           grid.Counters
	Raw         *grid.Doc
}

var fileCounters = []string{"count_read", "sum_number_of_bytes_read", "sum_timer_read",
	"count_write", "sum_number_of_bytes_write", "sum_timer_write", "count_misc"} // misc = fsync 등

func newFile(row *grid.Doc) File {
	d := row.Lower()
	return File{d.Str("file_name"), d.Str("event_name"), grid.ReadCounters(d, fileCounters), row}
}
func (f File) Key() string             { return f.Path }
func (f File) Counters() grid.Counters { return f.c }

// kind는 이벤트 이름의 마지막 부분이다: innodb_data_file, innodb_log_file, binlog, relaylog…
func (f File) kind() string { return f.Event[strings.LastIndex(f.Event, "/")+1:] }

// short는 경로의 마지막 두 부분이다 (schema/table.ibd).
func (f File) short() string {
	p := strings.Split(strings.TrimRight(strings.ReplaceAll(f.Path, `\`, "/"), "/"), "/")
	return strings.Join(p[max(0, len(p)-2):], "/")
}

func fileBytes(c grid.Counters) float64 {
	return c["sum_number_of_bytes_read"] + c["sum_number_of_bytes_write"]
}

// 요청 하나당 걸린 ms.
func readLatency(c grid.Counters) float64 { return ratio(c["sum_timer_read"]/psPerMs, c["count_read"]) }
func writeLatency(c grid.Counters) float64 {
	return ratio(c["sum_timer_write"]/psPerMs, c["count_write"])
}

func fileOrder(a, b grid.Rated[File]) int {
	return cmp.Or(cmp.Compare(fileBytes(b.R), fileBytes(a.R)), cmp.Compare(a.Row.Path, b.Row.Path))
}

// Digest는 events_statements_summary_by_digest의 (스키마, 다이제스트) 하나의 누적값이다.
type Digest struct {
	DB, Digest string
	c          grid.Counters
	LastSeen   time.Time
	Text       string
	Raw        *grid.Doc
}

var digestCounters = []string{"count_star", "sum_timer_wait", "sum_lock_time", "sum_errors", "sum_rows_sent",
	"sum_rows_examined", "sum_created_tmp_disk_tables", "sum_no_index_used", "sum_no_good_index_used"}

func newDigest(row *grid.Doc) Digest {
	d := row.Lower()
	return Digest{d.Str("schema_name"), d.Str("digest"), grid.ReadCounters(d, digestCounters), d.Time("last_seen"),
		statement(d.Str("digest_text")), row}
}
func (q Digest) Key() [2]string          { return [2]string{q.DB, q.Digest} }
func (q Digest) Counters() grid.Counters { return q.c }

func digestOrder(a, b grid.Rated[Digest]) int {
	return cmp.Or(cmp.Compare(b.R["sum_timer_wait"], a.R["sum_timer_wait"]), cmp.Compare(b.Row.c["sum_timer_wait"], a.Row.c["sum_timer_wait"]))
}

// isMonitoring은 모니터링·시스템 문장이다 (P 모드에서 숨긴다). 다이제스트 텍스트에는 주석이 없다.
func (q Digest) isMonitoring() bool {
	t := strings.ToUpper(q.Text)
	for _, p := range []string{"SHOW ", "SET ", "SELECT `UNIX_TIMESTAMP`", "SELECT UNIX_TIMESTAMP"} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	for _, p := range []string{"`INFORMATION_SCHEMA`", "`PERFORMANCE_SCHEMA`", "INFORMATION_SCHEMA .", "PERFORMANCE_SCHEMA ."} {
		if strings.Contains(t, p) {
			return true
		}
	}
	return false
}

// --- 복제 (R 모드) ---

// Channel은 SHOW REPLICA STATUS(또는 SHOW SLAVE STATUS)의 채널 하나다.
type Channel struct {
	Name, Source          string
	IORunning, SQLRunning string
	Lag                   *float64
	Position              string
	Detail                string // 마지막 오류, 없으면 스레드 상태
	Raw                   *grid.Doc
}

func newChannel(d *grid.Doc) Channel {
	first := func(keys ...string) string { // 버전마다 컬럼 이름이 다르다
		for _, k := range keys {
			if v := d.Str(k); v != "" {
				return v
			}
		}
		return ""
	}
	pos := func(keys ...string) string { return cmp.Or(first(keys...), "0") }
	c := Channel{
		Name: first("Channel_Name", "Connection_name"), Source: first("Source_Host", "Master_Host"),
		IORunning: first("Replica_IO_Running", "Slave_IO_Running"), SQLRunning: first("Replica_SQL_Running", "Slave_SQL_Running"),
		Lag: d.OptNum("Seconds_Behind_Source"),
		Position: "read " + first("Source_Log_File", "Master_Log_File") + ":" + pos("Read_Source_Log_Pos", "Read_Master_Log_Pos") +
			" exec " + first("Relay_Source_Log_File", "Relay_Master_Log_File") + ":" + pos("Exec_Source_Log_Pos", "Exec_Master_Log_Pos"),
		Detail: cmp.Or(grid.OneLine(first("Last_IO_Error", "Last_SQL_Error", "Last_Error")),
			first("Replica_SQL_Running_State", "Slave_SQL_Running_State"), first("Replica_IO_State", "Slave_IO_State")),
		Raw: d,
	}
	if c.Lag == nil {
		c.Lag = d.OptNum("Seconds_Behind_Master")
	}
	if port := first("Source_Port", "Master_Port"); port != "" && port != "0" {
		c.Source += ":" + port
	}
	return c
}

func (c *Channel) healthy() bool { return c.IORunning == "Yes" && c.SQLRunning == "Yes" }

// Member는 Group Replication 멤버 하나다.
type Member struct {
	Host                 string
	Port                 int64
	State, Role, Version string
	Local                bool
	Raw                  *grid.Doc
}

func newMember(row *grid.Doc, localUUID string) Member {
	d := row.Lower()
	return Member{d.Str("member_host"), int64(d.Num("member_port")), d.Str("member_state"), d.Str("member_role"), d.Str("member_version"),
		localUUID != "" && d.Str("member_id") == localUUID, row}
}

type ReplStatus struct {
	Channels []Channel
	Members  []Member
	Binlog   *grid.Doc // SHOW BINARY LOG STATUS (R 모드에서만)
	Replicas int       // 연결된 복제본 수 (Binlog Dump 스레드)
	Err      string
}

func (r *ReplStatus) role() string {
	switch {
	case len(r.Members) > 0:
		for _, m := range r.Members {
			if m.Local && m.Role != "" {
				return "GR " + strings.ToLower(m.Role)
			}
		}
		return "GR member"
	case len(r.Channels) > 0:
		return "replica"
	case r.Replicas > 0:
		return "source"
	}
	return "standalone"
}

// lag는 가장 느린 채널의 지연(초)이다. 알 수 없으면 nil.
func (r *ReplStatus) lag() *float64 {
	if r == nil {
		return nil
	}
	var out *float64
	for i := range r.Channels {
		if l := r.Channels[i].Lag; l != nil && (out == nil || *l > *out) {
			out = l
		}
	}
	return out
}

func (r *ReplStatus) broken() bool {
	return r != nil && slices.ContainsFunc(r.Channels, func(c Channel) bool { return !c.healthy() })
}

// --- 스키마 (O 모드) ---

type TableInfo struct {
	Schema, Name, Engine    string
	Rows, Data, Index, Free float64
}

func newTable(row *grid.Doc) TableInfo {
	d := row.Lower()
	return TableInfo{d.Str("table_schema"), d.Str("table_name"), d.Str("engine"), d.Num("table_rows"), d.Num("data_length"),
		d.Num("index_length"), d.Num("data_free")}
}

func (t *TableInfo) size() float64 { return t.Data + t.Index }

type Schema struct {
	Name    string
	Engines string
	Tables  []TableInfo // 큰 것부터
	Total   TableInfo   // 합계
}

func isSystemSchema(name string) bool {
	switch name {
	case "mysql", "sys", "performance_schema", "information_schema":
		return true
	}
	return false
}

func groupSchemas(tables []TableInfo) []Schema {
	var out []Schema
	index := map[string]int{}
	for _, t := range tables {
		i, ok := index[t.Schema]
		if !ok {
			i = len(out)
			index[t.Schema] = i
			out = append(out, Schema{Name: t.Schema})
		}
		s := &out[i]
		s.Tables = append(s.Tables, t)
		s.Total.Rows += t.Rows
		s.Total.Data += t.Data
		s.Total.Index += t.Index
		s.Total.Free += t.Free
	}
	for i := range out {
		s, engines := &out[i], map[string]bool{}
		for _, t := range s.Tables {
			if t.Engine != "" {
				engines[t.Engine] = true
			}
		}
		s.Engines = strings.Join(slices.Sorted(maps.Keys(engines)), ",")
		slices.SortStableFunc(s.Tables, func(a, b TableInfo) int { return cmp.Compare(b.size(), a.size()) })
	}
	return out
}

// --- 사용자 (U 모드) ---

type UserGroup struct {
	User, Host       string
	Active, Sleeping int
	MaxSecs          float64
	DBs              string
	Sessions         []*Session
}

// groupUsers는 세션을 사용자@클라이언트 호스트별로 묶는다.
func groupUsers(sessions []*Session) []*UserGroup {
	var out []*UserGroup
	index := map[[2]string]*UserGroup{}
	for _, s := range sessions {
		k := [2]string{s.User, clientHost(s.Host)}
		u := index[k]
		if u == nil {
			u = &UserGroup{User: k[0], Host: k[1]}
			index[k] = u
			out = append(out, u)
		}
		u.Sessions = append(u.Sessions, s)
		if s.Command == "Sleep" {
			u.Sleeping++
		} else if s.active() {
			u.Active++
			u.MaxSecs = max(u.MaxSecs, s.Secs)
		}
	}
	for _, u := range out {
		dbs := map[string]bool{}
		for _, s := range u.Sessions {
			if s.DB != "" {
				dbs[s.DB] = true
			}
		}
		u.DBs = strings.Join(slices.Sorted(maps.Keys(dbs)), ",")
	}
	slices.SortStableFunc(out, func(a, b *UserGroup) int {
		return cmp.Or(len(b.Sessions)-len(a.Sessions), cmp.Compare(a.User, b.User), cmp.Compare(a.Host, b.Host))
	})
	return out
}
