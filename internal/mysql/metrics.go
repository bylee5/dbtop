package mysql

import (
	"cmp"
	"fmt"
	"strings"

	"dbtop/internal/grid"
)

// 상태 표본에서 파생된 지표: 특정 시점의 게이지 값과 연속된 두 표본으로 계산한 초당 변화율.

// sample은 상태 표본 하나다. doc의 구조:
//
//	host, port, version, version_comment, my_id, ts(UNIX 초), now
//	status:  SHOW GLOBAL STATUS
//	vars:    SHOW GLOBAL VARIABLES 일부 (이름은 소문자, 캐시)
//	metrics: information_schema.INNODB_METRICS 일부
type sample struct {
	doc  *grid.Doc
	repl *ReplStatus
}

func (s *sample) stat(name string) float64   { return s.doc.Num("status", name) }
func (s *sample) vars(name string) string    { return s.doc.Str("vars", name) }
func (s *sample) varNum(name string) float64 { return s.doc.Num("vars", name) }
func (s *sample) isOn(name string) bool      { return strings.EqualFold(s.vars(name), "ON") }

// rateStatus는 이름 → SHOW GLOBAL STATUS 변수. 여러 변수면 합한다.
var rateStatus = map[string][]string{
	"questions": {"Questions"},
	"select":    {"Com_select"},
	"insert":    {"Com_insert", "Com_insert_select"},
	"update":    {"Com_update", "Com_update_multi"},
	"delete":    {"Com_delete", "Com_delete_multi"},
	"writes": {"Com_insert", "Com_insert_select", "Com_update", "Com_update_multi", "Com_delete", "Com_delete_multi",
		"Com_replace", "Com_replace_select"},
	"commit":             {"Com_commit"},
	"rollback":           {"Com_rollback"},
	"slow":               {"Slow_queries"},
	"connections":        {"Connections"},
	"aborted":            {"Aborted_connects", "Aborted_clients"},
	"tmp_disk":           {"Created_tmp_disk_tables"},
	"full_join":          {"Select_full_join"},
	"scan":               {"Select_scan"},
	"rows_read":          {"Innodb_rows_read"},
	"rows_inserted":      {"Innodb_rows_inserted"},
	"rows_updated":       {"Innodb_rows_updated"},
	"rows_deleted":       {"Innodb_rows_deleted"},
	"rows_changed":       {"Innodb_rows_inserted", "Innodb_rows_updated", "Innodb_rows_deleted"},
	"bp_read_requests":   {"Innodb_buffer_pool_read_requests"},
	"bp_reads":           {"Innodb_buffer_pool_reads"},
	"bp_write_requests":  {"Innodb_buffer_pool_write_requests"},
	"pages_flushed":      {"Innodb_buffer_pool_pages_flushed"},
	"bp_wait_free":       {"Innodb_buffer_pool_wait_free"},
	"read_ahead":         {"Innodb_buffer_pool_read_ahead"},
	"read_ahead_evicted": {"Innodb_buffer_pool_read_ahead_evicted"},
	"data_reads":         {"Innodb_data_reads"},
	"data_writes":        {"Innodb_data_writes"},
	"data_read":          {"Innodb_data_read"},
	"data_written":       {"Innodb_data_written"},
	"data_fsyncs":        {"Innodb_data_fsyncs"},
	"dblwr_pages":        {"Innodb_dblwr_pages_written"},
	"log_written":        {"Innodb_os_log_written"},
	"log_write_requests": {"Innodb_log_write_requests"},
	"log_waits":          {"Innodb_log_waits"},
	"log_fsyncs":         {"Innodb_os_log_fsyncs"},
	"row_lock_waits":     {"Innodb_row_lock_waits"},
	"row_lock_time":      {"Innodb_row_lock_time"}, // ms
	"bytes_in":           {"Bytes_received"},
	"bytes_out":          {"Bytes_sent"},
	"threads_created":    {"Threads_created"},
	"deadlocks":          {"Innodb_deadlocks"}, // MariaDB. MySQL은 INNODB_METRICS의 lock_deadlocks
}

// productName: "8.0.36" → "MySQL 8.0.36", "11.4.2-MariaDB-ubu2404" → "MariaDB 11.4.2", Percona → "Percona 8.0.35-27".
func productName(version, comment string) string {
	v := strings.TrimSpace(version)
	low := strings.ToLower(v + " " + comment)
	base, _, _ := strings.Cut(v, "-")
	switch {
	case strings.Contains(low, "mariadb"):
		return "MariaDB " + base
	case strings.Contains(low, "percona"):
		v, _, _ = strings.Cut(v, "-log")
		return "Percona " + v
	}
	return "MySQL " + base
}

func edition(comment string) string {
	c := strings.ToLower(comment)
	for _, e := range [][2]string{{"enterprise", "Enterprise"}, {"community", "Community"},
		{"percona xtradb cluster", "PXC"}, {"source distribution", "source"}} {
		if strings.Contains(c, e[0]) {
			return e[1]
		}
	}
	return ""
}

// gauges는 상태 표본 하나에서 얻는 특정 시점의 값이다.
type gauges struct {
	*sample
	host, version, edition, role     string
	port                             int64
	readOnly                         bool
	conns, maxConns, running         float64
	bpPages, bpFree, bpDirty         float64
	pageSize, redoCapacity           float64
	rowLockCurrent                   float64
	historyLen, checkpointAge, lag   *float64
	pendReads, pendWrites, pendSyncs float64
}

func newGauges(s *sample) gauges {
	g := gauges{
		sample: s, host: cmp.Or(s.doc.Str("host"), s.vars("hostname")), port: int64(s.doc.Num("port")),
		version: productName(s.doc.Str("version"), s.doc.Str("version_comment")), edition: edition(s.doc.Str("version_comment")),
		role: "standalone", readOnly: s.isOn("super_read_only") || s.isOn("read_only"),
		conns: s.stat("Threads_connected"), maxConns: s.varNum("max_connections"), running: s.stat("Threads_running"),
		bpPages: s.stat("Innodb_buffer_pool_pages_total"), bpFree: s.stat("Innodb_buffer_pool_pages_free"),
		bpDirty:  s.stat("Innodb_buffer_pool_pages_dirty"),
		pageSize: cmp.Or(s.stat("Innodb_page_size"), s.varNum("innodb_page_size"), 16384),
		redoCapacity: cmp.Or(s.varNum("innodb_redo_log_capacity"),
			s.varNum("innodb_log_file_size")*max(1, s.varNum("innodb_log_files_in_group"))),
		rowLockCurrent: s.stat("Innodb_row_lock_current_waits"),
		historyLen:     s.doc.OptNum("metrics", "trx_rseg_history_len"), checkpointAge: s.doc.OptNum("metrics", "log_lsn_checkpoint_age"),
		lag:       s.repl.lag(),
		pendReads: s.stat("Innodb_data_pending_reads"), pendWrites: s.stat("Innodb_data_pending_writes"),
		pendSyncs: s.stat("Innodb_data_pending_fsyncs"),
	}
	if s.repl != nil && s.repl.Err == "" {
		g.role = s.repl.role()
	}
	return g
}

func (g *gauges) connPct() float64  { return grid.Pct(g.conns, g.maxConns) }
func (g *gauges) dirtyPct() float64 { return grid.Pct(g.bpDirty, g.bpPages) }
func (g *gauges) freePct() float64  { return grid.Pct(g.bpFree, g.bpPages) }

// roleRO는 쓰기가 막힌 소스·단독 서버를 표시한다 (복제본은 보통 읽기 전용이라 표시하지 않는다).
func (g *gauges) roleRO() string {
	return g.role + grid.When(g.readOnly && (g.role == "standalone" || g.role == "source"), " (ro)")
}

func (g *gauges) roleText() string {
	switch r := g.roleRO(); {
	case g.lag != nil:
		return fmt.Sprintf("%s lag %.0fs", r, *g.lag)
	case r == "replica":
		return r + " lag NULL"
	default:
		return r
	}
}

// rates는 두 상태 표본의 차이다.
type rates struct {
	cur, prev *sample
	dt        float64
}

// newRates의 시간은 서버 시각 기준이라 네트워크 지연에 영향받지 않는다.
// 그 사이에 서버가 재시작됐거나(Uptime 감소) 표본이 하나뿐이면 nil.
func newRates(cur, prev *sample) *rates {
	if cur == nil || prev == nil || cur.stat("Uptime") < prev.stat("Uptime") {
		return nil
	}
	c, p := cur.doc.OptNum("ts"), prev.doc.OptNum("ts")
	if c == nil || p == nil || *c <= *p {
		return nil
	}
	return &rates{cur, prev, *c - *p}
}

// per는 rateStatus의 초당 값이다.
func (r *rates) per(name string) float64 {
	var c, p float64
	for _, v := range rateStatus[name] {
		c += r.cur.stat(v)
		p += r.prev.stat(v)
	}
	return max(0, c-p) / r.dt
}

func (r *rates) deadlocks() float64 {
	d := max(0, r.cur.doc.Num("metrics", "lock_deadlocks")-r.prev.doc.Num("metrics", "lock_deadlocks")) / r.dt
	return cmp.Or(d, r.per("deadlocks"))
}

// hitRatio는 이 구간의 버퍼 풀 적중률(%)이다.
func (r *rates) hitRatio() float64 {
	return max(0, 100-grid.Pct(r.per("bp_reads"), r.per("bp_read_requests")))
}

// rowLockWaitMs는 이 구간에서 행 락 대기 한 번의 평균 시간이다.
func (r *rates) rowLockWaitMs() float64 {
	return ratio(r.per("row_lock_time"), r.per("row_lock_waits"))
}

func ratio(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return a / b
}
