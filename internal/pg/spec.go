package pg

import (
	"fmt"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

// Spec은 postgresqltop의 화면 정의다.
var Spec = &core.Spec{
	Name: AppName,
	Modes: []core.Mode{
		{Key: Queries, Title: "Query List", Sessions: true, Empty: "no active backends (i = include idle and background)"},
		{Key: Transactions, Title: "Transactions", Sessions: true, Empty: "no open transactions"},
		{Key: Locks, Title: "Blocking & Lock Waits", Sessions: true, Empty: "no blocking right now"},
		{Key: Waits, Title: "Wait Events (sampled)", Empty: "no active backends sampled yet"},
		{Key: Status, Title: "Status Over Time", Empty: "collecting… (a row appears after every refresh)"},
		{Key: Buffers, Title: "Buffers, Checkpoints & WAL"},
		{Key: Replication, Title: "Replication", Empty: "no standbys, replication slots or wal receiver"},
		{Key: IO, Title: "Table I/O & Activity", Empty: "no table activity in the last interval (i = show all)"},
		{Key: Statements, Title: "Top Statements (pg_stat_statements)", Empty: "no statements ran in the last interval (i = show all)"},
		{Key: Databases, Title: "Databases"},
		{Key: Vacuum, Title: "Vacuum & Wraparound", Empty: "no user tables in this database"},
		{Key: Overview, Title: "All Servers"},
	},
	Overview: Overview, Default: Queries, Background: Status, Status: Status,
	Help: append([]core.HelpLine{
		{Text: "Modes (upper-case, like innotop)"},
		{Key: "Q", Text: "Query list — backends that are running or idle in transaction"},
		{Key: "T", Text: "Transactions — open transactions, idle in transaction, prepared (2PC)"},
		{Key: "L", Text: "Blocking — blocking chains (head blocker first) and the awaited lock"},
		{Key: "W", Text: "Wait events — sampled wait_event per refresh, average active sessions"},
		{Key: "S", Text: "Status over time — one row of key rates per refresh"},
		{Key: "B", Text: "Buffers — hit ratio, checkpointer, bgwriter, WAL, temp files, settings"},
		{Key: "R", Text: "Replication — standbys, lag in bytes / time, slots, wal receiver"},
		{Key: "I", Text: "Table I/O — scans, tuples, block reads per table (current database)"},
		{Key: "P", Text: "Top statements — pg_stat_statements by time per second"},
		{Key: "D", Text: "Databases — size, TPS, hit ratio, temp, deadlocks, XID age"},
		{Key: "V", Text: "Vacuum — dead tuples, last (auto)vacuum, running vacuums, wraparound"},
		{Key: "A", Text: "All servers — one summary row per server; Enter opens it"},
		{},
		{Text: "Actions"},
		{Key: "↑ ↓ PgUp PgDn", Text: "select row"},
		{Key: "Enter / e", Text: "show details of the selected row (full query text)"},
		{Key: "k", Text: "terminate the selected backend (pg_terminate_backend)"},
		{Key: "x", Text: "cancel its running query (pg_cancel_backend)"},
		{Key: "f or /", Text: "filter rows by substring;  c clears the filter"},
		{Key: "< > ← →", Text: "change sort column;  r reverses the order"},
		{Key: "i", Text: "toggle idle / background backends and inactive rows"},
	}, core.ActionHelp...),
	KeysHint: "Q T L W S B R I P D V A: modes │ ↑↓ select │ ⏎ detail │ k kill x cancel │ f filter │ < > r sort │ " +
		"i idle │ s interval │ p pause │ n/w server │ ? help │ q quit",
	NothingToKill: "nothing to kill here (select a backend in Q, T or L mode)",

	NewServer:      newServer,
	Header:         header,
	OverviewHeader: overviewHeader,
	Table:          build,
	OverviewTable:  overview,
	// innotop처럼 k = 연결 종료 (pg_terminate_backend), x = 쿼리만 취소 (pg_cancel_backend)
	KillPrompt: func(t grid.KillTarget, key string) (grid.KillTarget, string) {
		if key == "x" {
			t.Action = "cancel"
			return t, fmt.Sprintf("cancel the running query of pid %d? (y/N)", t.ID)
		}
		t.Action = "terminate"
		return t, fmt.Sprintf("terminate pid %d%s? (y/N)", t.ID, grid.When(t.What == "transaction", " and roll back its transaction"))
	},
	Baseline: func(mode byte) bool {
		switch mode {
		case Status, Waits, Buffers, IO, Statements, Databases, Locks:
			return true
		}
		return false
	},
	SampleWait: func(mode byte, interval float64) float64 {
		if mode == Statements {
			return max(interval, statementsMinInterval.Seconds())
		}
		return interval
	},
}
