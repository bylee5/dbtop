package pg

import (
	"embed"
	"strings"
)

//go:embed sql/*.sql
var sqlFiles embed.FS

// sql은 sql/<name>.sql을 읽고 {키}를 값으로 바꾼다.
func sql(name string, kv ...string) string {
	b, err := sqlFiles.ReadFile("sql/" + name + ".sql")
	if err != nil {
		panic(err) // 빌드에 포함된 파일이다
	}
	for i := 0; i+1 < len(kv); i += 2 {
		kv[i] = "{" + kv[i] + "}"
	}
	return strings.NewReplacer(kv...).Replace(strings.TrimSpace(string(b)))
}

// pick은 서버 버전에 따라 SQL 조각을 고른다.
func pick(cond bool, yes, no string) string {
	if cond {
		return yes
	}
	return no
}

// statusSQL은 서버 상태 전체를 한 번의 왕복(행 하나)으로 가져온다. 버전별로 컬럼이 다르다.
func statusSQL(v int) string {
	bgw := sql(pick(v >= 170000, "status_bgw_17", "status_bgw"))
	walstat := pick(v >= 140000, sql("status_walstat"), "NULL::json")
	return sql("status", "bgw", bgw, "walstat", walstat)
}

const (
	whereActive = "a.state IS DISTINCT FROM 'idle'"
	whereAll    = "true"
)

func sessionsSQL(where string, locks bool) string {
	cols, join := "NULL AS lock_type, NULL AS lock_mode, NULL AS lock_target", ""
	if locks {
		cols, join = "lk.lock_type, lk.lock_mode, lk.lock_target", sql("sessions_lock_join")
	}
	return sql("sessions", "where", where, "lock_cols", cols, "lock_join", join)
}

func statementsSQL(v int, schema string) string {
	return sql("statements",
		"total", pick(v >= 130000, "total_exec_time", "total_time"),
		"top", pick(v >= 140000, "AND s.toplevel", ""),
		"schema", `"`+strings.ReplaceAll(schema, `"`, `""`)+`"`)
}

func slotsSQL(v int) string {
	return sql("repl_slots", "wal_status", pick(v >= 130000, "s.wal_status", "NULL::text"))
}

func receiverSQL(v int) string {
	return sql("repl_receiver", "sender", pick(v >= 110000, "w.sender_host || ':' || w.sender_port", "''"))
}

var settingNames = []string{
	"shared_buffers", "effective_cache_size", "work_mem", "maintenance_work_mem", "wal_buffers",
	"max_wal_size", "checkpoint_timeout", "checkpoint_completion_target", "bgwriter_delay",
	"bgwriter_lru_maxpages", "autovacuum_max_workers", "autovacuum_naptime", "max_connections",
	"huge_pages", "wal_level", "synchronous_commit", "full_page_writes", "track_io_timing",
}

func settingsSQL() string {
	return sql("settings", "names", "'"+strings.Join(settingNames, "','")+"'")
}
