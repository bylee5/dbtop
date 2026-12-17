// Package mssql은 mssqltop의 SQL Server 전용 부분이다.
package mssql

import (
	"cmp"
	"strings"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

const AppName = "mssqltop"

// 화면 모드. innotop과 똑같이 대문자 키로 선택한다.
const (
	Queries      = 'Q' // 실행 중인 요청 (dm_exec_requests)
	Transactions = 'T' // 열린 트랜잭션 (idle in transaction 포함)
	Locks        = 'L' // 블로킹 체인과 락 대기
	Waits        = 'W' // 대기 유형별 초당 대기 시간 (dm_os_wait_stats)
	Status       = 'S' // 갱신마다 주요 지표를 한 줄씩
	Buffers      = 'B' // 메모리 / 버퍼 풀
	Replication  = 'R' // Always On 가용성 그룹
	IO           = 'I' // 데이터베이스 파일별 I/O (dm_io_virtual_file_stats)
	PlanCache    = 'P' // 플랜 캐시 기준 상위 쿼리 (dm_exec_query_stats)
	Databases    = 'D' // 데이터베이스 크기·상태·백업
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

// Session은 세션 하나와 (있으면) 그 세션이 실행 중인 요청이다.
type Session struct {
	SPID         int64
	Active       bool // 실행 중인 요청이 있는가
	Status       string
	Secs         float64 // 요청 경과 시간, idle 세션은 마지막 요청 이후 경과 시간
	Command, DB  string
	Login, Host  string
	Program      string
	WaitType     string
	WaitMs       float64
	WaitResource string
	LockMode     string
	BlockedBy    int64
	CPUMs        float64
	LogicalReads float64
	OpenTran     int64
	UserProcess  bool
	Text         string // 현재 문장 (한 줄)
	Raw          *grid.Doc
}

func newSession(d *grid.Doc) Session {
	s := Session{
		SPID: int64(d.Num("session_id")), Active: d.Get("request_id") != nil,
		Status: cmp.Or(d.Str("req_status"), d.Str("sess_status")), Command: d.Str("command"), DB: d.Str("db"),
		Login: d.Str("login_name"), Host: d.Str("host_name"), Program: d.Str("program_name"),
		WaitType: d.Str("wait_type"), WaitMs: d.Num("wait_time"), WaitResource: d.Str("wait_resource"),
		LockMode: d.Str("lock_mode"), BlockedBy: int64(d.Num("blocking_session_id")), OpenTran: int64(d.Num("open_tran")),
		UserProcess: d.Num("is_user_process") != 0, Text: statement(cmp.Or(d.Str("statement"), d.Str("batch_text"))), Raw: d,
	}
	if s.Active {
		s.Secs, s.CPUMs, s.LogicalReads = d.Num("elapsed_ms")/1000, d.Num("req_cpu_time"), d.Num("req_logical_reads")
	} else {
		s.Secs = secsBetween(d.Time("now"), d.Time("last_request_end_time"))
		s.CPUMs, s.LogicalReads = d.Num("sess_cpu_time"), d.Num("sess_logical_reads")
	}
	return s
}

// isBackground는 사용자 작업이 아닌 항목(시스템 세션, idle 세션, WAITFOR 대기 등)이다.
// innotop이 Sleep 스레드를 숨기듯 기본으로 숨긴다.
func (s *Session) isBackground() bool {
	switch s.WaitType {
	case "BROKER_RECEIVE_WAITFOR", "SP_SERVER_DIAGNOSTICS_SLEEP", "XE_LIVE_TARGET_TVF":
		return true // 사용자 세션이지만 일하는 중이 아니다 (예: Service Broker)
	}
	return !s.UserProcess || !s.Active
}

func blockingChains(ss []Session) []core.Chain {
	return core.BlockingChains(len(ss), func(i int) int64 { return ss[i].SPID },
		func(i int) int64 { return ss[i].BlockedBy }, func(i int) float64 { return ss[i].WaitMs })
}

var txnStates = []string{"initializing", "initialized", "active", "ended", "commit started", "prepared",
	"committed", "rolling back", "rolled back"}

var isolationLevels = []string{"unspecified", "read uncommitted", "read committed", "repeatable read", "serializable", "snapshot"}

func nameOf(names []string, v float64, missing string) string {
	if i := int(v); i >= 0 && i < len(names) {
		return names[i]
	}
	return missing
}

// Txn은 열린 트랜잭션 하나다.
type Txn struct {
	SPID, TxnID   int64
	Name          string
	Active        bool // 요청이 실행 중인가 (false = idle in transaction)
	State         string
	OpenSecs      float64
	IdleSecs      float64
	LogBytes      float64
	DBs, Login    string
	Host, Program string
	Isolation     string
	Text          string
	Raw           *grid.Doc
}

func newTxn(d *grid.Doc) Txn {
	t := Txn{
		SPID: int64(d.Num("session_id")), TxnID: int64(d.Num("transaction_id")), Name: d.Str("name"),
		Active: d.Get("request_id") != nil, State: nameOf(txnStates, d.Num("transaction_state"), d.Str("transaction_state")),
		OpenSecs: secsBetween(d.Time("now"), d.Time("transaction_begin_time")), LogBytes: d.Num("log_bytes"),
		DBs: d.Str("dbs"), Login: d.Str("login_name"), Host: d.Str("host_name"), Program: d.Str("program_name"),
		Isolation: nameOf(isolationLevels, d.Num("isolation"), ""), Text: statement(d.Str("statement")), Raw: d,
	}
	if !t.Active {
		t.IdleSecs = secsBetween(d.Time("now"), d.Time("last_request_end_time"))
	}
	return t
}

// --- 대기 통계 ---

// benignWaits는 문제를 뜻하지 않는 대기다 (유휴 스레드, 백그라운드 작업 등). 기본으로 숨긴다.
var benignWaits = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`
BROKER_EVENTHANDLER BROKER_RECEIVE_WAITFOR BROKER_TASK_STOP BROKER_TO_FLUSH
BROKER_TRANSMITTER CHECKPOINT_QUEUE CHKPT CLR_AUTO_EVENT CLR_MANUAL_EVENT
CLR_SEMAPHORE CXCONSUMER DBMIRROR_DBM_EVENT DBMIRROR_EVENTS_QUEUE DBMIRROR_WORKER_QUEUE
DBMIRRORING_CMD DIRTY_PAGE_POLL DISPATCHER_QUEUE_SEMAPHORE EXECSYNC FSAGENT
FT_IFTS_SCHEDULER_IDLE_WAIT FT_IFTSHC_MUTEX HADR_CLUSAPI_CALL
HADR_FILESTREAM_IOMGR_IOCOMPLETION HADR_LOGCAPTURE_WAIT HADR_NOTIFICATION_DEQUEUE
HADR_TIMER_TASK HADR_WORK_QUEUE KSOURCE_WAKEUP LAZYWRITER_SLEEP LOGMGR_QUEUE
MEMORY_ALLOCATION_EXT ONDEMAND_TASK_QUEUE PARALLEL_REDO_DRAIN_WORKER
PARALLEL_REDO_LOG_CACHE PARALLEL_REDO_TRAN_LIST PARALLEL_REDO_WORKER_SYNC
PARALLEL_REDO_WORKER_WAIT_WORK PREEMPTIVE_OS_FLUSHFILEBUFFERS
PREEMPTIVE_XE_GETTARGETSTATE PVS_PREALLOCATE PWAIT_ALL_COMPONENTS_INITIALIZED
PWAIT_DIRECTLOGCONSUMER_GETNEXT PWAIT_EXTENSIBILITY_CLEANUP_TASK
QDS_PERSIST_TASK_MAIN_LOOP_SLEEP QDS_ASYNC_QUEUE QDS_CLEANUP_STALE_QUERIES_TASK_MAIN_LOOP_SLEEP
QDS_SHUTDOWN_QUEUE REDO_THREAD_PENDING_WORK REQUEST_FOR_DEADLOCK_SEARCH RESOURCE_QUEUE
SERVER_IDLE_CHECK SLEEP_BPOOL_FLUSH SLEEP_DBSTARTUP SLEEP_DCOMSTARTUP SLEEP_MASTERDBREADY
SLEEP_MASTERMDREADY SLEEP_MASTERUPGRADED SLEEP_MSDBSTARTUP SLEEP_SYSTEMTASK SLEEP_TASK
SLEEP_TEMPDBSTARTUP SNI_HTTP_ACCEPT SOS_WORK_DISPATCHER SP_SERVER_DIAGNOSTICS_SLEEP
SQLTRACE_BUFFER_FLUSH SQLTRACE_INCREMENTAL_FLUSH_SLEEP SQLTRACE_WAIT_ENTRIES
STARTUP_DEPENDENCY_MANAGER UCS_SESSION_REGISTRATION VDI_CLIENT_OTHER WAIT_FOR_RESULTS
WAITFOR WAITFOR_TASKSHUTDOWN WAIT_XTP_RECOVERY WAIT_XTP_HOST_WAIT WAIT_XTP_OFFLINE_CKPT_NEW_LOG
WAIT_XTP_CKPT_CLOSE XE_BUFFERMGR_ALLPROCESSED_EVENT XE_DISPATCHER_JOIN XE_DISPATCHER_WAIT
XE_LIVE_TARGET_TVF XE_TIMER_EVENT SOS_WORKER_MIGRATION`) {
		m[w] = true
	}
	return m
}()

func isBenignWait(name string) bool {
	return benignWaits[name] || strings.HasPrefix(name, "SLEEP_") || strings.HasPrefix(name, "PREEMPTIVE_XE_")
}

// waitCategories는 위에서부터 처음 맞는 것을 쓴다. "="로 시작하면 전체 일치, 아니면 접두사.
var waitCategories = []struct{ name, patterns string }{
	{"Lock", "LCK_"},
	{"Buffer IO", "PAGEIOLATCH_ =IO_COMPLETION =ASYNC_IO_COMPLETION =BACKUPIO"},
	{"Buffer Latch", "PAGELATCH_"},
	{"Latch", "LATCH_"},
	{"Tran Log IO", "=WRITELOG =LOGBUFFER =LOG_RATE_GOVERNOR LOGMGR"},
	{"CPU", "=THREADPOOL SOS_"},
	{"Parallelism", "CX EXCHANGE HT"},
	{"Network IO", "=ASYNC_NETWORK_IO NET_"},
	{"Memory", "RESOURCE_SEMAPHORE CMEMTHREAD"},
	{"Replication", "HADR_"},
	{"Preemptive", "PREEMPTIVE_"},
}

// waitCategory는 대기 유형의 대략적인 분류다 (Query Store의 wait category와 비슷하게).
func waitCategory(name string) string {
	name = strings.ToUpper(name)
	for _, c := range waitCategories {
		for _, p := range strings.Fields(c.patterns) {
			if whole, ok := strings.CutPrefix(p, "="); ok && name == whole || !ok && strings.HasPrefix(name, p) {
				return c.name
			}
		}
	}
	return "Other"
}

// --- 파일 I/O, 플랜 캐시 ---

var fileCounters = []string{"num_of_reads", "num_of_bytes_read", "io_stall_read_ms",
	"num_of_writes", "num_of_bytes_written", "io_stall_write_ms"}

// FileRaw는 dm_io_virtual_file_stats의 파일 하나다.
type FileRaw struct {
	id                   [2]int64 // database_id, file_id
	DB, File, Kind, Path string
	Size                 float64
	c                    grid.Counters
	Raw                  *grid.Doc
}

func newFile(d *grid.Doc) FileRaw {
	return FileRaw{[2]int64{int64(d.Num("database_id")), int64(d.Num("file_id"))}, d.Str("db"), d.Str("file_name"),
		d.Str("type_desc"), d.Str("physical_name"), d.Num("size_bytes"), grid.ReadCounters(d, fileCounters), d}
}
func (f FileRaw) Key() [2]int64           { return f.id }
func (f FileRaw) Counters() grid.Counters { return f.c }

type fileRate = grid.Rated[FileRaw]

func fileBytes(f fileRate) float64 { return f.R["num_of_bytes_read"] + f.R["num_of_bytes_written"] }

// 요청 하나당 걸린 ms.
func readLatency(c grid.Counters) float64  { return ratio(c["io_stall_read_ms"], c["num_of_reads"]) }
func writeLatency(c grid.Counters) float64 { return ratio(c["io_stall_write_ms"], c["num_of_writes"]) }

func fileOrder(a, b fileRate) int {
	return cmp.Or(cmp.Compare(fileBytes(b), fileBytes(a)), cmp.Compare(a.Row.DB, b.Row.DB), cmp.Compare(a.Row.File, b.Row.File))
}

var queryCounters = []string{"execs", "cpu_us", "elapsed_us", "logical_reads"}

// QueryRaw는 query_hash 하나로 묶은 dm_exec_query_stats 누적값이다.
type QueryRaw struct {
	hash     string
	c        grid.Counters
	Plans    int64
	LastExec time.Time
	DB, Text string
	Raw      *grid.Doc
}

func newQuery(d *grid.Doc) QueryRaw {
	return QueryRaw{d.Str("query_hash"), grid.ReadCounters(d, queryCounters), int64(d.Num("plans")), d.Time("last_exec"),
		d.Str("db"), statement(d.Str("statement")), d}
}
func (q QueryRaw) Key() string             { return q.hash }
func (q QueryRaw) Counters() grid.Counters { return q.c }

func queryOrder(a, b grid.Rated[QueryRaw]) int {
	return cmp.Or(cmp.Compare(b.R["cpu_us"], a.R["cpu_us"]), cmp.Compare(b.Row.c["cpu_us"], a.Row.c["cpu_us"]))
}

// --- Always On, 데이터베이스 ---

// ReplicaDB는 가용성 그룹의 (복제본, 데이터베이스) 하나다.
type ReplicaDB struct {
	AG, Replica, Role   string
	Connected, Health   string
	AvailMode           string
	DB, SyncState       string
	Suspended, Local    bool
	SendQueue, SendRate float64 // KB
	RedoQueue, RedoRate float64
	LastCommit          time.Time
	Lag                 *float64 // 초
	Raw                 *grid.Doc
}

type ReplStatus struct {
	Rows []ReplicaDB
	Err  string // Always On을 쓰지 않을 때(또는 조회가 실패했을 때)
}

func newReplStatus(rows []*grid.Doc) *ReplStatus {
	out := &ReplStatus{}
	// 지연 = 같은 (AG, DB)에서 프라이머리의 마지막 커밋 시각 - 이 복제본의 마지막 커밋 시각
	primary := map[[2]string]time.Time{}
	for _, d := range rows {
		r := ReplicaDB{
			AG: d.Str("ag"), Replica: d.Str("replica_server_name"), Role: d.Str("role_desc"),
			Connected: d.Str("connected_state_desc"), Health: d.Str("synchronization_health_desc"),
			AvailMode: d.Str("availability_mode_desc"), DB: d.Str("db"), SyncState: d.Str("synchronization_state_desc"),
			Suspended: d.Num("is_suspended") != 0, Local: d.Num("is_local") != 0,
			SendQueue: d.Num("log_send_queue_size"), SendRate: d.Num("log_send_rate"),
			RedoQueue: d.Num("redo_queue_size"), RedoRate: d.Num("redo_rate"), LastCommit: d.Time("last_commit_time"), Raw: d,
		}
		if r.Role == "PRIMARY" && !r.LastCommit.IsZero() {
			primary[[2]string{r.AG, r.DB}] = r.LastCommit
		}
		out.Rows = append(out.Rows, r)
	}
	for i := range out.Rows {
		r := &out.Rows[i]
		if p, ok := primary[[2]string{r.AG, r.DB}]; ok && !r.LastCommit.IsZero() {
			lag := secsBetween(p, r.LastCommit)
			r.Lag = &lag
		}
	}
	return out
}

// localLag는 이 서버(로컬 복제본)의 데이터베이스 중 가장 큰 지연이다.
func (r *ReplStatus) localLag() *float64 {
	if r == nil {
		return nil
	}
	var out *float64
	for i := range r.Rows {
		if x := &r.Rows[i]; x.Local && x.Lag != nil && (out == nil || *x.Lag > *out) {
			out = x.Lag
		}
	}
	return out
}

type DBInfo struct {
	Name, State, Recovery string
	Compat, Files         int64
	DataSize, LogSize     float64
	LogUsedPct            *float64
	LogReuseWait          string
	LastFull, LastLog     time.Time
	Raw                   *grid.Doc
}

func newDB(d *grid.Doc) DBInfo {
	return DBInfo{
		Name: d.Str("name"), State: d.Str("state_desc"), Recovery: d.Str("recovery_model_desc"),
		Compat: int64(d.Num("compatibility_level")), Files: int64(d.Num("files")),
		DataSize: d.Num("data_bytes"), LogSize: d.Num("log_bytes"), LogUsedPct: d.OptNum("log_used_pct"),
		LogReuseWait: d.Str("log_reuse_wait_desc"), LastFull: d.Time("last_full"), LastLog: d.Time("last_log"), Raw: d,
	}
}
