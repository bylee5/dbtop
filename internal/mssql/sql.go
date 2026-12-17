package mssql

import (
	"embed"
	"maps"
	"slices"
	"strings"
)

// 모든 파일은 "/* mssqltop */"로 시작한다. P 모드가 이 표시로 우리 자신의 쿼리를 숨긴다.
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

// statusSQL은 서버 상태 전체를 한 번의 왕복(결과 집합 여러 개)으로 가져온다.
var statusSQL = func() string {
	names := map[string]bool{}
	for _, m := range []map[string]string{rateCounters, gaugeCounters} {
		for _, key := range m {
			_, name, _ := strings.Cut(key, "/")
			names["N'"+strings.ReplaceAll(name, "'", "''")+"'"] = true
		}
	}
	return sql("status", "counters", strings.Join(slices.Sorted(maps.Keys(names)), ", "))
}()

const (
	whereActive = "r.session_id IS NOT NULL"
	whereAll    = "1 = 1"
)

func sessionsSQL(where string, locks bool) string {
	cols, join := "NULL AS lock_mode, NULL AS lock_resource_type", ""
	if locks {
		cols, join = "lk.request_mode AS lock_mode, lk.resource_type AS lock_resource_type", sql("sessions_lock_join")
	}
	return sql("sessions", "where", where, "lock_cols", cols, "lock_join", join)
}
