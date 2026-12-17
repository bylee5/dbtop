package oracle

import (
	"embed"
	"strings"
)

// 모든 파일은 "/* oracletop */"로 시작한다. P 모드가 이 표시로 우리 자신의 쿼리를 숨긴다.
// 문장은 실행마다 바뀌지 않아야 한다 (리터럴을 끼워 넣으면 매번 하드 파싱이 일어난다).
//
// Diagnostics / Tuning Pack이 필요한 뷰(V$ACTIVE_SESSION_HISTORY, DBA_HIST_*, V$SQL_MONITOR 등)는 쓰지 않는다.
//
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

const notSelf = "(s.program IS NULL OR s.program <> '" + AppName + "')"

// sessionsSQL: 블로킹은 다른 인스턴스의 세션이 막을 수 있으므로 GV$로 본다.
func sessionsSQL(mode byte, showIdle bool) string {
	views := `(SELECT TO_NUMBER(SYS_CONTEXT('USERENV', 'INSTANCE')) AS inst_id, v.* FROM v$session v) s
  LEFT JOIN v$process p ON p.addr = s.paddr
  LEFT JOIN v$sess_io i ON i.sid = s.sid`
	where := notSelf
	switch {
	case mode == Locks:
		views = `gv$session s
  LEFT JOIN gv$process p ON p.inst_id = s.inst_id AND p.addr = s.paddr
  LEFT JOIN gv$sess_io i ON i.inst_id = s.inst_id AND i.sid = s.sid`
		const waiting = "blocking_session_status = 'VALID' AND state = 'WAITING' AND wait_class NOT IN ('Commit', 'Idle')"
		where = "(s." + strings.ReplaceAll(strings.ReplaceAll(waiting, "AND state", "AND s.state"), "AND wait", "AND s.wait") +
			")\n    OR (s.inst_id, s.sid) IN (SELECT blocking_instance, blocking_session FROM gv$session WHERE " + waiting + ")"
	case !showIdle:
		where += " AND s.type = 'USER' AND s.status IN ('ACTIVE', 'KILLED')"
	}
	return sql("sessions", "views", views, "where", where)
}
