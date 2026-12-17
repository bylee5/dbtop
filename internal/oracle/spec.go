package oracle

import (
	"fmt"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

// Spec은 oracletop의 화면 정의다.
var Spec = &core.Spec{
	Name: AppName,
	Modes: []core.Mode{
		{Key: Queries, Title: "Session List", Sessions: true, Empty: "no active sessions (i = include idle sessions)"},
		{Key: Transactions, Title: "Transactions", Sessions: true, Empty: "no open transactions"},
		{Key: Locks, Title: "Blocking & Lock Waits", Sessions: true, Empty: "no blocking right now"},
		{Key: Waits, Title: "Wait Events"},
		{Key: Status, Title: "Status Over Time", Empty: "collecting… (a row appears after every refresh)"},
		{Key: Buffers, Title: "Memory, Redo & Undo"},
		{Key: Replication, Title: "Data Guard"},
		{Key: IO, Title: "File I/O", Empty: "no file I/O in the last interval (i = show all)"},
		{Key: TopSQL, Title: "Top SQL (cursor cache)", Empty: "no SQL ran in the last interval (i = show all)"},
		{Key: Tablespaces, Title: "Tablespaces"},
		{Key: Overview, Title: "All Servers"},
	},
	Overview: Overview, Default: Queries, Background: Status, Status: Status,
	Help: append([]core.HelpLine{
		{Text: "Modes (upper-case, like innotop)"},
		{Key: "Q", Text: "Session list — active sessions and their SQL (v$session)"},
		{Key: "T", Text: "Transactions — open transactions and undo use, incl. idle ones"},
		{Key: "L", Text: "Blocking — blocking chains (head blocker first), all RAC instances"},
		{Key: "W", Text: "Wait events — wait time per second by event (v$system_event)"},
		{Key: "S", Text: "Status over time — one row of key rates per refresh"},
		{Key: "B", Text: "Memory, redo & undo — SGA, PGA, hit ratio, redo logs"},
		{Key: "R", Text: "Data Guard — archive destinations, transport / apply lag"},
		{Key: "I", Text: "File I/O — reads/writes and latency per data / temp file"},
		{Key: "P", Text: "Top SQL — by elapsed time (v$sqlstats)"},
		{Key: "D", Text: "Tablespaces — size and use, TEMP, fast recovery area"},
		{Key: "A", Text: "All servers — one summary row per server; Enter opens it"},
		{},
		{Text: "Actions"},
		{Key: "↑ ↓ PgUp PgDn", Text: "select row"},
		{Key: "Enter / e", Text: "show details of the selected row (full SQL text)"},
		{Key: "k", Text: "kill the selected session (rolls back its transaction)"},
		{Key: "x", Text: "cancel only the running SQL (18c or later)"},
		{Key: "f or /", Text: "filter rows by substring;  c clears the filter"},
		{Key: "< > ← →", Text: "change sort column;  r reverses the order"},
		{Key: "i", Text: "toggle idle sessions / idle waits / inactive rows"},
	}, core.ActionHelp...),
	KeysHint: "Q T L W S B R I P D A: modes │ ↑↓ select │ ⏎ detail │ k kill x cancel SQL │ f filter │ < > r sort │ " +
		"i idle │ s interval │ p pause │ n/w server │ ? help │ q quit",
	NothingToKill: "nothing to kill here (select a user session in Q, T or L mode)",
	KillCancelled: "kill cancelled",

	NewServer:      newServer,
	Header:         header,
	OverviewHeader: overviewHeader,
	Table:          build,
	OverviewTable:  overview,
	KillPrompt: func(t grid.KillTarget, key string) (grid.KillTarget, string) {
		d, _ := t.Data.(killData)
		who := fmt.Sprintf("%d,%d", t.ID, d.serial) + grid.When(d.inst > 0, "@%d", d.inst)
		if key == "x" {
			t.Action = actionCancel
			return t, fmt.Sprintf("cancel the running SQL of session %s? (y/N)", who)
		}
		return t, fmt.Sprintf("KILL session %s%s? (y/N)", who, grid.When(t.What == "transaction", " and roll back its transaction"))
	},
	Baseline: func(mode byte) bool {
		switch mode {
		case Status, Waits, Buffers, IO, TopSQL:
			return true
		}
		return false
	},
	SampleWait: func(mode byte, interval float64) float64 {
		if mode == TopSQL {
			return max(interval, queriesMinInterval.Seconds())
		}
		return interval
	},
}
