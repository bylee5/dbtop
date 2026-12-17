package mongo

import (
	"dbtop/internal/core"
	"dbtop/internal/grid"
)

// Spec은 mongodbtop의 화면 정의다.
var Spec = &core.Spec{
	Name: AppName,
	Modes: []core.Mode{
		{Key: Queries, Title: "Query List", Sessions: true, Empty: "no active operations (i = include idle connections)"},
		{Key: Transactions, Title: "Transactions", Sessions: true, Empty: "no open transactions"},
		{Key: Locks, Title: "Lock Waits", Sessions: true, Empty: "no operations are waiting for locks"},
		{Key: Commands, Title: "Command Summary"},
		{Key: Status, Title: "Status Over Time", Empty: "collecting… (a row appears after every refresh)"},
		{Key: Buffers, Title: "WiredTiger Cache & Tickets"},
		{Key: Replication, Title: "Replication Status"},
		{Key: Top, Title: "Collection Activity (top)"},
		{Key: Databases, Title: "Database Sizes"},
		{Key: Overview, Title: "All Servers"},
	},
	Overview: Overview, Default: Queries, Background: Status, Status: Status,
	Help: append([]core.HelpLine{
		{Text: "Modes (upper-case, like innotop)"},
		{Key: "Q", Text: "Query list — running operations from $currentOp"},
		{Key: "T", Text: "Transactions — open multi-document transactions"},
		{Key: "L", Text: "Lock waits — ops waiting for locks, latches or flow control"},
		{Key: "C", Text: "Command summary — metrics.commands totals and rates"},
		{Key: "S", Text: "Status over time — one row of key rates per refresh"},
		{Key: "B", Text: "WiredTiger cache, eviction and tickets"},
		{Key: "R", Text: "Replication — replica set members, lag, oplog window"},
		{Key: "O", Text: "Collection activity — per-namespace load from `top`"},
		{Key: "D", Text: "Database sizes — dbStats for every database"},
		{Key: "A", Text: "All servers — one summary row per server; Enter opens it"},
		{},
		{Text: "Actions"},
		{Key: "↑ ↓ PgUp PgDn", Text: "select row"},
		{Key: "Enter / e", Text: "show the full document of the selected row"},
		{Key: "k / x", Text: "kill the selected operation (T mode: kill session)"},
		{Key: "f or /", Text: "filter rows by substring;  c clears the filter"},
		{Key: "< > ← →", Text: "change sort column;  r reverses the order"},
		{Key: "i", Text: "toggle idle connections / inactive rows"},
	}, core.ActionHelp...),
	KeysHint: "Q T L C S B R O D A: modes │ ↑↓ select │ ⏎ detail │ k kill │ f filter │ < > r sort │ " +
		"i idle │ s interval │ p pause │ n/w server │ ? help │ q quit",
	NothingToKill: "nothing to kill here (select a row in Q, T or L mode)",
	KillCancelled: "kill cancelled",

	NewServer:      newServer,
	Header:         header,
	OverviewHeader: overviewHeader,
	Table:          build,
	OverviewTable:  overview,
	KillPrompt: func(t grid.KillTarget, _ string) (grid.KillTarget, string) {
		if t.What == "session" {
			return t, "Kill session " + str(t.Data.(*grid.Doc), "id") + " and abort its transaction? (y/N)"
		}
		return t, "Kill operation " + compact(t.Data) + "? (y/N)"
	},
	Baseline: func(mode byte) bool {
		switch mode {
		case Status, Commands, Buffers, Top:
			return true
		}
		return false
	},
	SampleWait: func(_ byte, interval float64) float64 { return interval },
}
