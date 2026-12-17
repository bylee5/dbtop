package mssql

import (
	"fmt"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

// Spec은 mssqltop의 화면 정의다.
var Spec = &core.Spec{
	Name: AppName,
	Modes: []core.Mode{
		{Key: Queries, Title: "Query List", Sessions: true, Empty: "no active requests (i = include idle sessions)"},
		{Key: Transactions, Title: "Transactions", Sessions: true, Empty: "no open transactions"},
		{Key: Locks, Title: "Blocking & Lock Waits", Sessions: true, Empty: "no blocking right now"},
		{Key: Waits, Title: "Wait Statistics"},
		{Key: Status, Title: "Status Over Time", Empty: "collecting… (a row appears after every refresh)"},
		{Key: Buffers, Title: "Memory & Buffer Pool"},
		{Key: Replication, Title: "Always On Replicas"},
		{Key: IO, Title: "File I/O", Empty: "no file I/O in the last interval (i = show all)"},
		{Key: PlanCache, Title: "Top Queries (plan cache)", Empty: "no queries ran in the last interval (i = show all)"},
		{Key: Databases, Title: "Databases"},
		{Key: Overview, Title: "All Servers"},
	},
	Overview: Overview, Default: Queries, Background: Status, Status: Status,
	Help: append([]core.HelpLine{
		{Text: "Modes (upper-case, like innotop)"},
		{Key: "Q", Text: "Query list — running requests (dm_exec_requests / sessions)"},
		{Key: "T", Text: "Transactions — open transactions, incl. idle in transaction"},
		{Key: "L", Text: "Blocking — blocking chains (head blocker first) and lock waits"},
		{Key: "W", Text: "Wait statistics — wait time per second by wait type"},
		{Key: "S", Text: "Status over time — one row of key rates per refresh"},
		{Key: "B", Text: "Memory & buffer pool — PLE, grants, lazy writes, clerks"},
		{Key: "R", Text: "Always On — AG replicas, send / redo queues, lag"},
		{Key: "I", Text: "File I/O — reads/writes and latency per database file"},
		{Key: "P", Text: "Top queries — plan cache by CPU (dm_exec_query_stats)"},
		{Key: "D", Text: "Databases — size, log usage, recovery model, backups"},
		{Key: "A", Text: "All servers — one summary row per server; Enter opens it"},
		{},
		{Text: "Actions"},
		{Key: "↑ ↓ PgUp PgDn", Text: "select row"},
		{Key: "Enter / e", Text: "show details of the selected row (full SQL text)"},
		{Key: "k / x", Text: "KILL the selected session (T mode: rolls back the transaction)"},
		{Key: "f or /", Text: "filter rows by substring;  c clears the filter"},
		{Key: "< > ← →", Text: "change sort column;  r reverses the order"},
		{Key: "i", Text: "toggle idle sessions / benign waits / inactive rows"},
	}, core.ActionHelp...),
	KeysHint: "Q T L W S B R I P D A: modes │ ↑↓ select │ ⏎ detail │ k kill │ f filter │ < > r sort │ " +
		"i idle │ s interval │ p pause │ n/w server │ ? help │ q quit",
	NothingToKill: "nothing to kill here (select a row in Q, T or L mode)",
	KillCancelled: "kill cancelled",

	NewServer:      newServer,
	Header:         header,
	OverviewHeader: overviewHeader,
	Table:          build,
	OverviewTable:  overview,
	// SQL Server에는 쿼리만 취소하는 명령이 없어 k와 x가 같다.
	KillPrompt: func(t grid.KillTarget, _ string) (grid.KillTarget, string) {
		return t, fmt.Sprintf("KILL session %d%s? (y/N)", t.ID, grid.When(t.What == "transaction", " and roll back its transaction"))
	},
	Baseline: func(mode byte) bool {
		switch mode {
		case Status, Waits, Buffers, IO, PlanCache, Locks:
			return true
		}
		return false
	},
	SampleWait: func(mode byte, interval float64) float64 {
		if mode == PlanCache {
			return max(interval, queriesMinInterval.Seconds())
		}
		return interval
	},
}
