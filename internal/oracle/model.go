// Package oracle은 oracletop의 Oracle Database 전용 부분이다.
package oracle

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

const AppName = "oracletop"

// 화면 모드. innotop과 똑같이 대문자 키로 선택한다.
const (
	Queries      = 'Q' // 실행 중인 SQL (v$session)
	Transactions = 'T' // 열린 트랜잭션 (v$transaction)
	Locks        = 'L' // 블로킹 체인 (gv$session)
	Waits        = 'W' // 대기 이벤트별 초당 대기 시간 (v$system_event)
	Status       = 'S' // 갱신마다 주요 지표를 한 줄씩
	Buffers      = 'B' // SGA, PGA, redo, undo
	Replication  = 'R' // Data Guard
	IO           = 'I' // 파일별 I/O (v$filestat, v$tempstat, v$iostat_file)
	TopSQL       = 'P' // 커서 캐시 기준 상위 SQL (v$sqlstats)
	Tablespaces  = 'D' // 테이블스페이스, TEMP, FRA
	Overview     = 'A' // 모든 서버를 한 줄씩 요약
)

func statement(text string) string { return grid.Truncate(grid.OneLine(text), 2000) }

// sessionID는 블로킹 체인에서 쓰는 번호다. RAC에서는 인스턴스마다 SID가 겹친다.
func sessionID(inst, sid int64) int64 {
	if sid <= 0 {
		return 0
	}
	return inst<<32 | sid
}

// commands는 v$sqlcommand에서 자주 보이는 것만 옮긴 것이다.
var commands = map[int]string{
	1: "CREATE TABLE", 2: "INSERT", 3: "SELECT", 6: "UPDATE", 7: "DELETE", 9: "CREATE INDEX", 10: "DROP INDEX", 11: "ALTER INDEX",
	12: "DROP TABLE", 15: "ALTER TABLE", 26: "LOCK TABLE", 35: "ALTER DATABASE", 40: "ALTER TABLESPACE", 42: "ALTER SESSION",
	44: "COMMIT", 45: "ROLLBACK", 47: "PL/SQL", 49: "ALTER SYSTEM", 50: "EXPLAIN", 62: "ANALYZE TABLE", 63: "ANALYZE INDEX",
	74: "CREATE MVIEW", 85: "TRUNCATE", 170: "CALL", 189: "MERGE",
}

func commandName(v float64) string {
	if v == 0 {
		return ""
	}
	return cmp.Or(commands[int(v)], "#"+grid.Disp(v))
}

var lockModes = []string{"", "NULL", "RS", "RX", "S", "SRX", "X"}

// lockMode는 enqueue 대기가 요청한 모드다 (p1 = 'XX'<<16 | 모드).
func lockMode(event string, p1 float64) string {
	if m := int64(p1) & 0xffff; strings.HasPrefix(event, "enq: ") && m > 0 && m < int64(len(lockModes)) {
		return lockModes[m]
	}
	return ""
}

// Session은 세션 하나다.
type Session struct {
	SID, Serial   int64
	Inst          int64
	ID, BlockedBy int64 // sessionID. 막는 세션이 없으면 0
	Blocker       string
	Active        bool
	Status        string
	Secs          float64 // 활성 세션은 SQL(또는 호출) 경과 시간, 유휴 세션은 마지막 호출 이후
	User, PDB     string
	Machine       string
	Program       string // 모듈이 있으면 모듈
	Command       string
	Wait          string // 대기 이벤트. 활성인데 기다리지 않으면 "ON CPU"
	WaitClass     string
	WaitMs        *float64 // 기다리는 중일 때만
	LockMode      string
	ObjectID      int64 // 락 대기의 대상 (없으면 0)
	ConID         int64
	InTxn         bool
	Reads, PGA    float64
	Background    bool // 서버 프로세스
	SQLID         string
	Text          string // 한 줄
	Object        string
	Raw           *grid.Doc
}

func newSession(d *grid.Doc) Session {
	s := Session{
		SID: int64(d.Num("sid")), Serial: int64(d.Num("serial")), Inst: int64(d.Num("inst_id")), Status: d.Str("status"),
		User: d.Str("username"), PDB: d.Str("pdb"), Machine: d.Str("machine"), Program: cmp.Or(d.Str("module"), d.Str("program")),
		Command: commandName(d.Num("command")), WaitClass: d.Str("wait_class"), ConID: int64(d.Num("con_id")), InTxn: d.Num("in_txn") != 0,
		Reads: d.Num("logical_reads"), PGA: d.Num("pga_used_mem"), Background: d.Str("type") == "BACKGROUND",
		SQLID: cmp.Or(d.Str("sql_id"), d.Str("prev_sql_id")), Secs: d.Num("last_call_et"), Raw: d,
	}
	s.Active = s.Status == "ACTIVE"
	s.ID = sessionID(s.Inst, s.SID)
	if b := int64(d.Num("blocking_session")); b > 0 {
		inst := int64(d.Num("blocking_instance"))
		s.BlockedBy, s.Blocker = sessionID(inst, b), strconv.FormatInt(b, 10)
		if inst != s.Inst {
			s.Blocker += fmt.Sprintf("@%d", inst)
		}
	}
	if s.Background {
		s.User = cmp.Or(s.User, "(background)")
	}
	if secs := d.OptNum("sql_secs"); s.Active && secs != nil {
		s.Secs = max(0, *secs)
	}
	if us := d.OptNum("wait_micro"); us != nil {
		ms := *us / 1000
		s.WaitMs, s.Wait = &ms, d.Str("event")
		s.LockMode = lockMode(s.Wait, d.Num("p1"))
		if strings.HasPrefix(s.Wait, "enq: TM") {
			s.ObjectID = int64(d.Num("p2"))
		} else if s.BlockedBy != 0 {
			s.ObjectID = max(0, int64(d.Num("row_wait_obj")))
		}
	} else if s.Active {
		s.Wait = "ON CPU"
	}
	return s
}

// isIdle은 ACTIVE로 나오지만 일하지 않는 세션이다 (메시지를 기다리는 병렬 슬레이브, AQ 프로세스 등).
// dbms_session.sleep은 Idle 클래스지만 사용자가 실행한 호출이므로 보여 준다.
func (s *Session) isIdle() bool {
	return s.Background || !s.Active && s.Status != "KILLED" ||
		s.WaitMs != nil && s.WaitClass == "Idle" && s.Wait != "PL/SQL lock timer"
}

func (s *Session) isBlocked() bool { return s.BlockedBy != 0 && s.WaitMs != nil }

func blockingChains(ss []Session) []core.Chain {
	return core.BlockingChains(len(ss), func(i int) int64 { return ss[i].ID },
		func(i int) int64 { return ss[i].BlockedBy }, func(i int) float64 { return grid.OrZero(ss[i].WaitMs) })
}

// Txn은 열린 트랜잭션 하나다.
type Txn struct {
	SID, Serial int64
	XID, State  string
	Active      bool // 호출이 실행 중인가 (false = idle in transaction)
	OpenSecs    float64
	IdleSecs    float64
	UndoBytes   float64
	UndoRecords float64
	Blocking    float64
	User, PDB   string
	Machine     string
	Program     string
	Name        string
	SQLID, Text string
	RollingBack bool
	Background  bool
	Raw         *grid.Doc
}

func newTxn(d *grid.Doc) Txn {
	t := Txn{
		SID: int64(d.Num("sid")), Serial: int64(d.Num("serial")), XID: d.Str("xid"), State: d.Str("status"), Active: d.Str("status") == "ACTIVE",
		OpenSecs: max(0, d.Num("open_secs")), UndoBytes: d.Num("undo_bytes"), UndoRecords: d.Num("undo_records"), Blocking: d.Num("blocking"),
		User: d.Str("username"), PDB: d.Str("pdb"), Machine: d.Str("machine"), Program: cmp.Or(d.Str("module"), d.Str("program")),
		Name: d.Str("txn_name"), SQLID: cmp.Or(d.Str("sql_id"), d.Str("prev_sql_id")), RollingBack: d.Num("rolling_back") != 0,
		Background: d.Str("type") == "BACKGROUND", Raw: d,
	}
	if t.State == "INACTIVE" {
		t.State = "IDLE"
	}
	if t.RollingBack {
		t.State = "ROLLBACK"
	}
	if !t.Active {
		t.IdleSecs = d.Num("last_call_et")
	}
	return t
}

// --- Data Guard ---

// ReplStatus는 Data Guard 구성이다. Rows는 주 DB에서는 보낼 대상, 스탠바이에서는 이 DB의 지연과 복구 프로세스.
type ReplStatus struct {
	Rows []ReplRow
	Err  string
	Lag  *float64 // 스탠바이의 적용 지연(초)
}

type ReplRow struct {
	Kind, Name   string
	Status, Mode string
	Seq, Applied *float64
	TransportLag *float64
	ApplyLag     *float64
	Note         string
	Bad          bool
	Raw          *grid.Doc
}

var intervalRe = regexp.MustCompile(`^\s*([+-]?)(\d+) (\d+):(\d+):(\d+(?:\.\d+)?)\s*$`)

// intervalSecs는 v$dataguard_stats의 "+00 00:00:05"를 초로 바꾼다. 값이 없으면 nil.
func intervalSecs(v string) *float64 {
	m := intervalRe.FindStringSubmatch(v)
	if m == nil {
		return nil
	}
	total := 0.0
	for i, scale := range []float64{86400, 3600, 60, 1} {
		f, _ := strconv.ParseFloat(m[i+2], 64)
		total += f * scale
	}
	if m[1] == "-" {
		total = -total
	}
	return &total
}

// destRows는 주 DB의 원격 아카이브 대상이다.
func destRows(rows []*grid.Doc) []ReplRow {
	return grid.MapRows(rows, func(d *grid.Doc) ReplRow {
		gap, sync := d.Str("gap_status"), d.Str("synchronization_status")
		r := ReplRow{
			Kind: "destination " + d.Str("dest_id"), Name: cmp.Or(d.Str("db_unique_name"), d.Str("destination")), Status: d.Str("status"),
			Mode: strings.TrimSpace(d.Str("transmit_mode") + " " + d.Str("recovery_mode")), Seq: d.OptNum("archived_seq"), Applied: d.OptNum("applied_seq"),
			Note: cmp.Or(strings.TrimSpace(d.Str("error")), strings.Trim(gap+", "+sync, ", ")), Raw: d,
		}
		r.Bad = d.Str("status") != "VALID" || gap != "" && gap != "NO GAP" || strings.TrimSpace(d.Str("error")) != ""
		return r
	})
}

// standbyRows는 스탠바이의 지연(v$dataguard_stats)과 복구 프로세스다.
func standbyRows(name string, stats, procs []*grid.Doc) ([]ReplRow, *float64) {
	value := map[string]string{}
	self := ReplRow{Kind: "this standby", Name: name, Status: "no lag data", Raw: grid.NewDoc()}
	for _, d := range stats {
		value[d.Str("name")] = d.Str("value")
		self.Raw.Set(d.Str("name"), d.Get("value"))
		if src := d.Str("source_db_unique_name"); src != "" {
			self.Note = "from " + src
		}
		if t := d.Str("time_computed"); t != "" {
			self.Raw.Set("time computed", t)
		}
	}
	self.TransportLag, self.ApplyLag = intervalSecs(value["transport lag"]), intervalSecs(value["apply lag"])
	if self.ApplyLag != nil || self.TransportLag != nil {
		self.Status = "receiving"
	}
	self.Bad = self.ApplyLag == nil
	rows := []ReplRow{self}
	for _, d := range procs {
		rows = append(rows, ReplRow{
			Kind: "process " + d.Str("name"), Name: d.Str("role"), Status: d.Str("action"), Mode: d.Str("client_role"), Seq: d.OptNum("seq"),
			Note: grid.When(d.Num("block") > 0, "block %s of %s", grid.FmtNum(d.Num("block")), grid.FmtNum(d.Num("block_count"))), Raw: d,
		})
	}
	return rows, self.ApplyLag
}

// --- 누적 카운터가 있는 행 ---

// FileRaw는 데이터/임시 파일 하나, 또는 그 밖의 파일 종류 하나다.
type FileRaw struct {
	Kind, PDB, Tablespace, Path string
	ID                          int64
	Size                        float64
	c                           grid.Counters
	Raw                         *grid.Doc
}

var fileCounters = []string{"reads", "writes", "read_bytes", "write_bytes", "read_ms", "write_ms"}

func newFile(d *grid.Doc) FileRaw {
	return FileRaw{Kind: d.Str("kind"), PDB: d.Str("pdb"), Tablespace: d.Str("tablespace"), Path: d.Str("path"), ID: int64(d.Num("id")),
		Size: d.Num("bytes"), c: grid.ReadCounters(d, fileCounters), Raw: d}
}

func (f FileRaw) Key() string             { return fmt.Sprint(f.Kind, f.ID) }
func (f FileRaw) Counters() grid.Counters { return f.c }

func fileBytes(x grid.Rated[FileRaw]) float64 { return x.R["read_bytes"] + x.R["write_bytes"] }

func ioLatency(c grid.Counters, what string) float64 { return ratio(c[what+"_ms"], c[what+"s"]) }

func fileOrder(a, b grid.Rated[FileRaw]) int {
	return cmp.Or(cmp.Compare(fileBytes(b), fileBytes(a)), cmp.Compare(a.Row.Kind, b.Row.Kind), cmp.Compare(a.Row.ID, b.Row.ID))
}

// SQLRaw는 v$sqlstats의 한 행(SQL과 실행 계획)이다.
type SQLRaw struct {
	SQLID, PDB, Text string
	Plan, ConID      int64
	Ago              float64
	c                grid.Counters
	Raw              *grid.Doc
}

var sqlCounters = []string{"executions", "elapsed_time", "cpu_time", "user_io_wait_time", "buffer_gets", "disk_reads", "rows_processed", "parse_calls"}

func newSQL(d *grid.Doc) SQLRaw {
	return SQLRaw{SQLID: d.Str("sql_id"), PDB: d.Str("pdb"), Text: statement(d.Str("sql_text")), Plan: int64(d.Num("plan_hash_value")),
		ConID: int64(d.Num("con_id")), Ago: max(0, d.Num("ago")), c: grid.ReadCounters(d, sqlCounters), Raw: d}
}

func (q SQLRaw) Key() string             { return fmt.Sprint(q.SQLID, " ", q.Plan, " ", q.ConID) }
func (q SQLRaw) Counters() grid.Counters { return q.c }

func sqlOrder(a, b grid.Rated[SQLRaw]) int {
	return cmp.Or(cmp.Compare(b.R["elapsed_time"], a.R["elapsed_time"]), cmp.Compare(b.Row.c["elapsed_time"], a.Row.c["elapsed_time"]),
		cmp.Compare(a.Row.Key(), b.Row.Key()))
}

// --- 공간 ---

// Space는 테이블스페이스 하나 또는 FRA다.
type Space struct {
	PDB, Name, Kind, Status string
	Size, Used              float64
	Max                     float64 // 자동 확장까지 포함한 한계
	Files                   float64
	AutoExtend              bool
	UsedPct                 *float64 // 한계 대비
	Raw                     *grid.Doc
}

func newSpace(d *grid.Doc) Space {
	s := Space{PDB: d.Str("pdb"), Name: d.Str("tablespace_name"), Kind: d.Str("contents"), Status: d.Str("status"), Size: d.Num("bytes"),
		Max: cmp.Or(d.Num("limit_bytes"), d.Num("max_bytes")), Used: d.Num("used_bytes"), Files: d.Num("files"), AutoExtend: d.Str("autoextend") == "YES", Raw: d}
	if s.Max = math.Max(s.Max, s.Size); s.Max > 0 && d.Get("used_bytes") != nil {
		s.UsedPct = grid.OptPct(s.Used, s.Max)
	}
	return s
}

func newFRA(d *grid.Doc) Space {
	used := d.Num("space_used") - d.Num("space_reclaimable")
	return Space{Name: "FRA " + d.Str("name"), Kind: "RECOVERY", Status: "ONLINE", Size: d.Num("space_limit"), Max: d.Num("space_limit"),
		Used: used, Files: d.Num("number_of_files"), UsedPct: grid.OptPct(used, d.Num("space_limit")), Raw: d}
}

func ratio(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return a / b
}
