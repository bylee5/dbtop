package mysql

import (
	"fmt"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

// Spec은 mysqltop의 화면 정의다.
var Spec = &core.Spec{
	Name: AppName,
	Modes: []core.Mode{
		{Key: Queries, Title: "Query List", Sessions: true, Empty: "no active threads (i = include sleeping / system threads)"},
		{Key: Transactions, Title: "InnoDB Transactions", Empty: "no open InnoDB transactions"},
		{Key: Locks, Title: "Lock Waits", Sessions: true, Empty: "no lock waits right now"},
		{Key: Deadlocks, Title: "Latest Deadlock", Empty: "no deadlock information"},
		{Key: Commands, Title: "Command Summary"},
		{Key: Waits, Title: "Wait Events", Empty: "no waits in the last interval (i = show all)"},
		{Key: Status, Title: "Status Over Time", Empty: "collecting… (a row appears after every refresh)"},
		{Key: Buffers, Title: "InnoDB Buffers"},
		{Key: IO, Title: "File I/O", Empty: "no file I/O in the last interval (i = show all)"},
		{Key: Replication, Title: "Replication", Empty: "no replication configured on this server"},
		{Key: Digests, Title: "Top Queries (digest)", Empty: "no statements ran in the last interval (i = show all)"},
		{Key: Schemas, Title: "Schemas"},
		{Key: Users, Title: "Users", Sessions: true},
		{Key: Overview, Title: "All Servers"},
	},
	Overview: Overview, Default: Queries, Background: Status, Status: Status,
	Help: append([]core.HelpLine{
		{Text: "Modes (upper-case, like innotop)"},
		{Key: "Q", Text: "Query list — threads from the processlist (with open InnoDB transaction age)"},
		{Key: "T", Text: "InnoDB transactions — incl. idle in transaction and lock waits"},
		{Key: "L", Text: "Lock waits — blocking chains (blocker first): InnoDB row locks + metadata locks"},
		{Key: "D", Text: "Deadlock — the latest detected deadlock (SHOW ENGINE INNODB STATUS)"},
		{Key: "C", Text: "Command summary — Com_* statements per second"},
		{Key: "W", Text: "Wait events — performance_schema wait time per second"},
		{Key: "S", Text: "Status over time — one row of key rates per refresh"},
		{Key: "B", Text: "InnoDB buffers — buffer pool, checkpoint age, redo, row operations"},
		{Key: "I", Text: "File I/O — reads/writes and latency per file (performance_schema)"},
		{Key: "R", Text: "Replication — replica channels, Group Replication members, binlog"},
		{Key: "P", Text: "Top queries — statement digests by time (performance_schema)"},
		{Key: "O", Text: "Schemas — tables, rows, data / index size per schema"},
		{Key: "U", Text: "Users — connections per user@host"},
		{Key: "A", Text: "All servers — one summary row per server; Enter opens it"},
		{},
		{Text: "Actions"},
		{Key: "↑ ↓ PgUp PgDn", Text: "select row"},
		{Key: "Enter / e", Text: "show details of the selected row (full query text)"},
		{Key: "k", Text: "KILL the selected connection (an open transaction is rolled back)"},
		{Key: "x", Text: "KILL QUERY — stop the running statement, keep the connection"},
		{Key: "f or /", Text: "filter rows by substring;  c clears the filter"},
		{Key: "< > ← →", Text: "change sort column;  r reverses the order"},
		{Key: "i", Text: "toggle sleeping / system threads, quiet rows, system schemas"},
	}, core.ActionHelp...),
	KeysHint: "Q T L D C W S B I R P O U A: modes │ ↑↓ select │ ⏎ detail │ k kill x kill query │ f filter │ " +
		"< > r sort │ i idle │ s interval │ p pause │ n/w server │ ? help │ q quit",
	NothingToKill: "nothing to kill here (select a row in Q, T or L mode)",
	KillCancelled: "kill cancelled",

	NewServer:      newServer,
	Header:         header,
	OverviewHeader: overviewHeader,
	Table:          build,
	OverviewTable:  overview,
	// innotop처럼 k = 연결 끊기(KILL), x = 실행 중인 문장만 중단(KILL QUERY)
	KillPrompt: func(t grid.KillTarget, key string) (grid.KillTarget, string) {
		if key == "x" {
			t.Action = "query"
			return t, fmt.Sprintf("KILL QUERY %d (stop the running statement only)? (y/N)", t.ID)
		}
		t.Action = "connection"
		return t, fmt.Sprintf("KILL connection %d%s? (y/N)", t.ID, grid.When(t.What == "transaction", " and roll back its transaction"))
	},
	Baseline: func(mode byte) bool {
		switch mode {
		case Status, Commands, Waits, Buffers, IO, Digests, Locks:
			return true
		}
		return false
	},
	SampleWait: func(mode byte, interval float64) float64 {
		if mode == Digests {
			return max(interval, digestsMinInterval.Seconds())
		}
		return interval
	},
}
