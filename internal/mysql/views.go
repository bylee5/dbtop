package mysql

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"dbtop/internal/core"
	. "dbtop/internal/grid" // 셀과 포맷 함수를 짧게 쓴다
)

// 서버 상태를 범용 테이블로 바꾼다. 같은 테이블이 TUI와 batch(TSV) 출력 양쪽에 쓰인다.

func perSec(v float64) string { return FmtBytes(v) + "/s" }

// header는 모든 모드 위에 표시되는 서버 정보, 처리량, 자원이다.
func header(s core.Server) []string {
	st := s.(*server)
	if st.status == nil {
		return []string{st.Name + ": waiting for first sample…"}
	}
	g := newGauges(st.status)
	num := func(name string) string { return FmtNum(g.stat(name)) }
	lines := []string{fmt.Sprintf("%s%s │ %s%s │ %s │ up %s │ conns %s/%s (%s) max used %s │ bp %s │ flush_log %s sync_binlog %s",
		g.host, When(g.port != 0, ":%d", g.port), g.version, When(g.edition != "", " %s", g.edition), g.roleText(),
		FmtSecs(g.stat("Uptime")), FmtNum(g.conns), FmtNum(g.maxConns), FmtPct(g.connPct()), num("Max_used_connections"),
		FmtBytes(g.varNum("innodb_buffer_pool_size")), cmp.Or(g.vars("innodb_flush_log_at_trx_commit"), "?"),
		cmp.Or(g.vars("sync_binlog"), "?"))}
	r := st.rates()
	if r == nil {
		return append(lines, "collecting baseline for rates…")
	}
	per := func(k string) string { return FmtRate(r.per(k)) }
	bytes := func(k string) string { return perSec(r.per(k)) }
	return append(lines,
		fmt.Sprintf("qps %s │ sel %s ins %s upd %s del %s │ commit %s rollback %s │ slow/s %s │ conn/s %s aborted %s │ "+
			"tmp disk/s %s │ full join/s %s scan/s %s",
			per("questions"), per("select"), per("insert"), per("update"), per("delete"), per("commit"), per("rollback"), per("slow"),
			per("connections"), per("aborted"), per("tmp_disk"), per("full_join"), per("scan")),
		fmt.Sprintf("threads run %s conn %s cached %s created/s %s │ row lock waits/s %s now %s avg %s │ deadlocks/s %s │ "+
			"history list %s │ open tables %s/%s",
			FmtNum(g.running), FmtNum(g.conns), num("Threads_cached"), per("threads_created"), per("row_lock_waits"),
			Disp(g.rowLockCurrent), FmtMs(r.rowLockWaitMs()), FmtRate(r.deadlocks()), OptText(g.historyLen, FmtNum, "n/a"),
			num("Open_tables"), FmtNum(g.varNum("table_open_cache"))),
		fmt.Sprintf("bp hit %s dirty %s free %s │ rows/s rd %s ins %s upd %s del %s │ disk rd/s %s flush/s %s │ "+
			"data r %s w %s │ redo %s │ net in %s out %s",
			FmtPct(r.hitRatio()), FmtPct(g.dirtyPct()), FmtPct(g.freePct()), per("rows_read"), per("rows_inserted"), per("rows_updated"),
			per("rows_deleted"), per("bp_reads"), per("pages_flushed"), bytes("data_read"), bytes("data_written"), bytes("log_written"),
			bytes("bytes_in"), bytes("bytes_out")))
}

func build(mode byte, s core.Server, showAll bool) *Table {
	st := s.(*server)
	var t *Table
	switch mode {
	case Queries:
		t = queriesTable(st, showAll)
	case Transactions:
		t = txnsTable(st)
	case Locks:
		t = locksTable(st)
	case Deadlocks:
		t = deadlockTable(st)
	case Commands:
		t = commandsTable(st, showAll)
	case Waits:
		t = waitsTable(st, showAll)
	case Status:
		t = statusTable(st)
	case Buffers:
		t = buffersTable(st)
	case IO:
		t = filesTable(st, showAll)
	case Replication:
		t = replTable(st)
	case Digests:
		t = digestsTable(st, showAll)
	case Schemas:
		t = schemasTable(st, showAll)
	default:
		t = usersTable(st, showAll)
	}
	if st.modeErr != "" && st.errMode == mode {
		t.Title = "not available: " + st.modeErr
	}
	return t
}

// --- A: 전체 서버 ---

func overviewHeader(servers []core.Server) []string {
	var up int
	var down []string
	var qps, conns, running float64
	var maxLag *float64
	for _, s := range servers {
		st := s.(*server)
		if st.Err != "" {
			down = append(down, st.Name)
			continue
		}
		if st.status == nil {
			continue
		}
		up++
		g := newGauges(st.status)
		conns += g.conns
		running += g.running
		if g.lag != nil && (maxLag == nil || *g.lag > *maxLag) {
			maxLag = g.lag
		}
		if r := st.rates(); r != nil {
			qps += r.per("questions")
		}
	}
	waiting := len(servers) - up - len(down)
	lines := []string{fmt.Sprintf("%d servers │ %d up │ %d down%s │ total qps %s │ conns %s │ running %s │ max replica lag %s",
		len(servers), up, len(down), When(waiting > 0, " │ %d connecting", waiting), FmtRate(qps), FmtNum(conns), FmtNum(running),
		OptText(maxLag, FmtSecs, "n/a"))}
	if len(down) > 0 {
		lines = append(lines, "DOWN: "+strings.Join(down[:min(5, len(down))], ", ")+When(len(down) > 5, " …"))
	}
	return lines
}

// overview는 서버마다 한 줄. Enter로 그 서버의 화면으로 들어간다.
func overview(servers []core.Server) *Table {
	t := &Table{
		Title: fmt.Sprintf("%d servers (Enter = open server, w = pick server)", len(servers)),
		Columns: []Column{
			Col("Server", 26), Col("Role", 16), Col("Version", 16), NumCol("Up", 7), NumCol("Conns", 6), NumCol("Run", 4), NumCol("QPS", 8),
			NumCol("Writes/s", 8), NumCol("Slow/s", 6), NumCol("Hit%", 6), NumCol("LkWait", 6), NumCol("HistLen", 7), NumCol("Lag", 6),
			Col("Status", 0),
		},
	}
	for i, s := range servers {
		st := s.(*server)
		tone, text := Normal, "ok"
		if st.Err != "" {
			tone, text = Bad, "DOWN: "+strings.ReplaceAll(st.Err, "status query failed: ", "")
		}
		if st.status == nil {
			if st.Err == "" {
				tone, text = Dim, "connecting…"
			}
			cells := []Cell{S(st.Name), S("")}
			for len(cells) < len(t.Columns)-1 {
				cells = append(cells, Blank())
			}
			t.Rows = append(t.Rows, Row{Cells: append(cells, S(text)), Tone: tone, Server: i})
			continue
		}
		g := newGauges(st.status)
		if st.Err == "" {
			switch {
			case st.status.repl.broken():
				tone, text = Bad, "replication stopped"
			case OrZero(g.lag) >= 10 || g.rowLockCurrent > 0 || g.connPct() >= 80:
				tone = Warn
			}
		}
		qps, writes, slow, hit := Blank(), Blank(), Blank(), Blank()
		if r := st.rates(); r != nil {
			qps, writes, slow = NF(r.per("questions"), FmtRate), NF(r.per("writes"), FmtRate), NF(r.per("slow"), FmtRate)
			hit = NF(r.hitRatio(), Fmt1)
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(st.Name), S(g.roleRO()), S(g.version), NF(g.stat("Uptime"), FmtSecs), NF(g.conns, FmtNum), NF(g.running, FmtNum),
				qps, writes, slow, hit, NF(g.rowLockCurrent, Disp), Opt(g.historyLen, FmtNum), Opt(g.lag, FmtSecs), S(text),
			},
			Tone: tone, Title: "server " + st.Name, Server: i,
			Detail: st.status.doc.Without("status").Without("vars").Without("metrics").With("variables", st.status.doc.Doc("vars"),
				"innodb_metrics", st.status.doc.Doc("metrics"), "global status", st.status.doc.Doc("status")),
		})
	}
	return t
}

// --- Q: 프로세스 목록 ---

func idCell(id int64) Cell { return N(float64(id), strconv.FormatInt(id, 10)) }

func countCell(n int) Cell { return idCell(int64(n)) }

// posCell은 0이면 빈칸으로 보여 준다.
func posCell(v float64, f func(float64) string) Cell {
	if v == 0 {
		return N(0, "")
	}
	return NF(v, f)
}

func killTarget(id int64, what string) *KillTarget {
	if id <= 0 {
		return nil
	}
	return &KillTarget{ID: id, What: what}
}

func (s *Session) tone() Tone {
	state := strings.ToLower(s.State)
	switch {
	case s.TrxState == "LOCK WAIT" || strings.Contains(state, "lock") && strings.Contains(state, "waiting"):
		return Bad
	case !s.active():
		return Dim
	}
	return WarnIf(s.Secs >= 10)
}

func optSecs(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func queriesTable(st *server, showAll bool) *Table {
	t := &Table{
		Columns: []Column{
			NumCol("ID", 7), Col("User", 12), Col("Host", 18), Col("DB", 12), Col("Command", 10), NumCol("Time", 7), Col("State", 22),
			NumCol("Trx", 7), NumCol("RowLk", 6), Col("Query", 0),
		},
		DefaultSort: Desc(5),
	}
	hidden := 0
	for i := range st.sessions {
		o := &st.sessions[i]
		if !showAll && o.isBackground() {
			hidden++
			continue
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				idCell(o.ID), S(o.User), S(o.Host), S(o.DB), S(o.Command), NF(o.Secs, FmtSecs), S(o.State), Opt(o.TrxSecs, FmtSecs),
				posCell(o.RowsLocked, FmtNum), S(o.Info),
			},
			Tone: o.tone(), Title: fmt.Sprintf("thread %d", o.ID), Kill: killTarget(o.ID, "connection"),
			Detail: o.Raw.With("trx_secs", optSecs(o.TrxSecs), "trx_state", o.TrxState, "trx_rows_locked", o.RowsLocked,
				"trx_rows_modified", o.RowsModified),
		})
	}
	t.Title = fmt.Sprintf("%d threads%s", len(t.Rows), When(hidden > 0, " (%d sleeping/background hidden; i = show)", hidden))
	return t
}

// --- T: InnoDB 트랜잭션 ---

func txnsTable(st *server) *Table {
	t := &Table{
		Columns: []Column{
			NumCol("ID", 7), Col("TrxID", 15), Col("State", 10), NumCol("Open", 7), NumCol("Idle", 7), NumCol("Wait", 6), NumCol("RowLk", 7),
			NumCol("RowMod", 7), NumCol("Tbl", 3), Col("Isolation", 15), Col("User", 12), Col("Host", 16), Col("DB", 12), Col("Query", 0),
		},
		DefaultSort: Desc(3),
	}
	idle, waiting := 0, 0
	for i := range st.txns {
		x := &st.txns[i]
		state, idleSecs := x.State, N(x.IdleSecs, "")
		if x.Idle {
			idle++
			idleSecs = NF(x.IdleSecs, FmtSecs)
			if state == "RUNNING" {
				state = "IDLE"
			}
		}
		if x.State == "LOCK WAIT" {
			waiting++
		}
		tone := WarnIf(x.OpenSecs >= 5 || x.State == "LOCK WAIT")
		if x.OpenSecs >= 30 {
			tone = Bad
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				idCell(x.Thread), S(x.ID), S(state), NF(x.OpenSecs, FmtSecs), idleSecs, posCell(x.WaitSecs, FmtSecs), NF(x.RowsLocked, FmtNum),
				NF(x.RowsModified, FmtNum), NF(x.TablesInUse, Disp), S(x.Isolation), S(x.User), S(x.Host), S(x.DB), S(x.Text),
			},
			Tone: tone, Detail: x.Raw, Title: fmt.Sprintf("transaction %s (thread %d)", x.ID, x.Thread),
			Kill: killTarget(x.Thread, "transaction"),
		})
	}
	t.Title = fmt.Sprintf("%d InnoDB transactions, %d idle in transaction, %d in lock wait (k = kill connection, rolls back)",
		len(t.Rows), idle, waiting)
	return t
}

// --- L: 락 대기 체인 ---

func locksTable(st *server) *Table {
	t := &Table{Columns: []Column{
		Col("ID", 10), NumCol("BlkBy", 6), NumCol("Blocking", 8), Col("Kind", 4), Col("Mode", 14), NumCol("Wait", 6), Col("Object", 24),
		Col("LockData", 14), Col("User", 10), Col("Command", 8), NumCol("Time", 7), NumCol("Trx", 7), Col("Query", 0),
	}}
	heads := 0
	for _, b := range blockingChains(st.sessions) {
		o := &st.sessions[b.Index]
		id, tone := idCell(o.ID), WarnIf(o.WaitSecs >= 5)
		if b.Depth == 0 {
			tone = Bad // 체인의 머리: 원인
			if b.Blocking > 0 {
				heads++
			}
		} else {
			id.Text = strings.Repeat("  ", b.Depth) + "└ " + id.Text
		}
		blockedBy, wait := N(0, ""), N(o.WaitSecs, "")
		if o.BlockedBy != 0 {
			blockedBy, wait = idCell(o.BlockedBy), NF(o.WaitSecs, FmtSecs)
			blockedBy.Text += When(len(o.Blockers) > 1, "+%d", len(o.Blockers)-1)
		}
		blockers := make([]string, len(o.Blockers))
		for i, id := range o.Blockers {
			blockers[i] = strconv.FormatInt(id, 10)
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				id, blockedBy, posCell(float64(b.Blocking), Disp), S(o.LockKind), S(o.LockMode), wait, S(o.Object), S(o.LockData), S(o.User),
				S(o.Command), NF(o.Secs, FmtSecs), Opt(o.TrxSecs, FmtSecs), S(o.Info),
			},
			Tone: tone, Title: fmt.Sprintf("thread %d", o.ID), Kill: killTarget(o.ID, "connection"),
			Detail: o.Raw.With("blocked_by", "["+strings.Join(blockers, ",")+"]", "lock_kind", o.LockKind, "lock_mode", o.LockMode,
				"lock_object", o.Object, "lock_data", o.LockData, "trx_secs", optSecs(o.TrxSecs)),
		})
	}
	t.Title = fmt.Sprintf("%d threads in %d lock-wait chains (blocker first; row = InnoDB, MDL = metadata)", len(t.Rows), heads)
	if r := st.rates(); r != nil {
		t.Title += fmt.Sprintf(" │ row lock waits/s %s │ deadlocks/s %s", FmtRate(r.per("row_lock_waits")), FmtRate(r.deadlocks()))
	}
	return t
}

// --- D: 마지막 교착 상태 ---

func deadlockTable(st *server) *Table {
	t := &Table{
		Title: "latest detected deadlock (SHOW ENGINE INNODB STATUS)",
		Columns: []Column{
			NumCol("No", 4), Col("Victim", 6), NumCol("Thread", 7), Col("TrxID", 12), NumCol("Active", 7), Col("User", 10), Col("Host", 14),
			NumCol("RowLk", 6), NumCol("Undo", 5), Col("Holds", 26), Col("Waits for", 26), Col("Query", 0),
		},
		Fixed: true,
	}
	d := st.deadlock
	if d == nil {
		return t
	}
	if d.Err != "" {
		t.Title = d.Err
		return t
	}
	t.Title = fmt.Sprintf("latest deadlock %s │ %d transactions │ victim (%d) was rolled back │ Enter = full text", d.When, len(d.Txns), d.Victim)
	for _, x := range d.Txns {
		tone, victim := Normal, ""
		if x.No == d.Victim {
			tone, victim = Bad, "VICTIM"
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				N(float64(x.No), fmt.Sprintf("(%d)", x.No)), S(victim), idCell(x.Thread), S(x.TrxID), NF(x.ActiveSecs, FmtSecs), S(x.User),
				S(x.Host), S(x.RowsLocked), S(x.Undo), S(x.Holds), S(x.Waits), S(x.Query),
			},
			Tone: tone, Text: d.Text, Title: "deadlock " + d.When,
		})
	}
	return t
}

// --- C: 명령 요약 ---

func commandsTable(st *server, showAll bool) *Table {
	t := &Table{
		Title:       "Com_* counters (statements executed by type)",
		Columns:     []Column{Col("Command", 28), NumCol("/s", 9), NumCol("Now%", 7), NumCol("Total", 10), NumCol("Total%", 7)},
		DefaultSort: Desc(1),
	}
	if st.status == nil {
		return t
	}
	type entry struct {
		name        string
		rate, total float64
	}
	var entries []entry
	var sumRate, sumTotal float64
	r := st.rates()
	for _, k := range st.status.doc.Doc("status").Keys() {
		name, ok := strings.CutPrefix(k, "Com_")
		if !ok || strings.HasPrefix(name, "stmt_reprepare") {
			continue
		}
		e := entry{name: name, total: st.status.stat(k)}
		if e.total <= 0 && !showAll {
			continue
		}
		if r != nil && r.prev.doc.Get("status", k) != nil {
			e.rate = max(0, e.total-r.prev.stat(k)) / r.dt
		}
		sumRate += e.rate
		sumTotal += e.total
		entries = append(entries, e)
	}
	for _, e := range entries {
		tone := Normal
		if e.rate == 0 {
			tone = Dim
		}
		t.Rows = append(t.Rows, Row{Tone: tone, Cells: []Cell{
			S(e.name), NF(e.rate, FmtRate), NF(Pct(e.rate, sumRate), FmtPct), NF(e.total, FmtNum), NF(Pct(e.total, sumTotal), FmtPct),
		}})
	}
	t.Title = fmt.Sprintf("%s statements/s across %d command types%s", FmtRate(sumRate), len(entries),
		When(!showAll, " (never-used hidden; i = show all)"))
	return t
}

// --- W: 대기 이벤트 ---

const (
	psOff    = "performance_schema is OFF (set performance_schema = ON in my.cnf and restart)"
	baseline = "collecting baseline… (rates appear after the second sample)"
)

func (s *server) psOff() bool {
	return s.status != nil && strings.EqualFold(s.status.vars("performance_schema"), "OFF")
}

func waitsTable(st *server, showAll bool) *Table {
	t := &Table{
		Title: baseline,
		Columns: []Column{
			Col("Event", 44), Col("Category", 12), NumCol("ms/s", 9), NumCol("Now%", 6), NumCol("Waits/s", 8), NumCol("AvgWait", 9),
			NumCol("TotalTime", 10), NumCol("Total%", 7), NumCol("Waits", 9),
		},
		DefaultSort: Desc(6),
	}
	var sumRate, sumTotal float64
	for _, e := range st.waits.Rows {
		sumRate += e.R["sum_timer_wait"] / psPerMs
		sumTotal += e.Row.c["sum_timer_wait"]
	}
	for _, e := range st.waits.Rows {
		rate, count, total, waits := e.R["sum_timer_wait"]/psPerMs, e.R["count_star"], e.Row.c["sum_timer_wait"], e.Row.c["count_star"]
		if !showAll && st.waits.Ready && rate == 0 {
			continue
		}
		avg := ratio(rate, count)
		if count == 0 {
			avg = ratio(total/psPerMs, waits)
		}
		tone := WarnIf(strings.Contains(e.Row.Name, "/lock/"))
		if rate == 0 {
			tone = Dim
		}
		t.Rows = append(t.Rows, Row{Tone: tone, Cells: []Cell{
			S(e.Row.Name), S(waitCategory(e.Row.Name)), NF(rate, FmtRate), NF(Pct(rate, sumRate), FmtPct), NF(count, FmtRate), NF(avg, FmtMs),
			N(total, FmtSecs(total/1e12)), NF(Pct(total, sumTotal), FmtPct), NF(waits, FmtNum),
		}})
	}
	if st.waits.Ready {
		t.DefaultSort = Desc(2)
		t.Title = fmt.Sprintf("%s ms waited per second (performance_schema wait events, idle excluded)%s", FmtRate(sumRate),
			When(!showAll, "; quiet events hidden, i = show all"))
	}
	if st.psOff() {
		t.Title = psOff
	}
	return t
}

// --- S: 시간별 상태 ---

// statusRow는 S 모드의 한 줄이다. 이력이 길어도 원본 표본을 붙잡지 않게 미리 만들어 둔다.
func statusRow(at time.Time, r *rates, g gauges) Row {
	per := func(k string) Cell { return NF(r.per(k), FmtRate) }
	bytes := func(k string) Cell { return NF(r.per(k), FmtBytes) }
	dl := r.deadlocks()
	return Row{Tone: WarnIf(g.rowLockCurrent > 0 || dl > 0), Cells: []Cell{
		S(at.Format("15:04:05")), per("questions"), per("select"), per("insert"), per("update"), per("delete"), per("commit"), per("slow"),
		NF(g.conns, FmtNum), NF(g.running, FmtNum), per("rows_read"), per("rows_changed"), NF(r.hitRatio(), Fmt1), per("bp_reads"),
		per("pages_flushed"), per("row_lock_waits"), NF(dl, FmtRate), per("tmp_disk"), bytes("log_written"), bytes("bytes_in"),
		bytes("bytes_out"), Opt(g.lag, func(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) }),
	}}
}

func statusTable(st *server) *Table {
	return &Table{
		Title: "one row per refresh, newest first; rates are per second",
		Columns: []Column{
			Col("Time", 8), NumCol("qps", 7), NumCol("sel", 7), NumCol("ins", 6), NumCol("upd", 6), NumCol("del", 6), NumCol("cmt", 6),
			NumCol("slow", 5), NumCol("conn", 5), NumCol("run", 4), NumCol("rowRd", 7), NumCol("rowChg", 6), NumCol("hit%", 5),
			NumCol("dskRd", 6), NumCol("flush", 6), NumCol("lkWt", 5), NumCol("dlck", 4), NumCol("tmpD", 5), NumCol("redo/s", 7),
			NumCol("netIn", 7), NumCol("netOut", 7), NumCol("lag", 5),
		},
		Rows: slices.Clone(st.history), Fixed: true,
	}
}

// --- B: InnoDB 버퍼 풀 / 로그 ---

var (
	lsnRe     = regexp.MustCompile(`Log sequence number\s+(\d+)`)
	ckptRe    = regexp.MustCompile(`Last checkpoint at\s+(\d+)`)
	flushedRe = regexp.MustCompile(`Log flushed up to\s+(\d+)`)
	insideRe  = regexp.MustCompile(`(\d+) queries inside InnoDB, (\d+) queries in queue`)
	hashRe    = regexp.MustCompile(`([\d.]+) hash searches/s, ([\d.]+) non-hash searches/s`)
)

func buffersTable(st *server) *Table {
	t := &Table{
		Title:   "InnoDB buffer pool, redo log and row operations",
		Columns: []Column{Col("Metric", 44), NumCol("Value", 36), NumCol("Rate", 14)},
		Fixed:   true,
	}
	if st.status == nil {
		return t
	}
	g, r := newGauges(st.status), st.rates()
	row := func(tone Tone, name, value, rate string) {
		t.Rows = append(t.Rows, Row{Cells: []Cell{S(name), S(value), S(rate)}, Tone: tone})
	}
	gauge := func(tone Tone, name, value string) { row(tone, name, value, "") }
	// 0이 아니면 tone으로 표시한다.
	rateAs := func(tone Tone, name, counter string, f func(float64) string) {
		v, text := 0.0, ""
		if r != nil {
			v = r.per(counter)
			text = f(v) + "/s"
		}
		if v == 0 {
			tone = Normal
		}
		row(tone, name, "", text)
	}
	rate := func(name, counter string) { rateAs(Normal, name, counter, FmtRate) }
	rateBytes := func(name, counter string) { rateAs(Normal, name, counter, FmtBytes) }
	grade := func(v, warn, bad float64) Tone {
		if v >= bad {
			return Bad
		}
		return WarnIf(v >= warn)
	}
	pages := func(n float64) string { return fmt.Sprintf("%s (%s)", FmtNum(n), FmtBytes(n*g.pageSize)) }
	lsnOf := func(re *regexp.Regexp) *float64 {
		if m := re.FindStringSubmatch(st.innodb["LOG"]); m != nil {
			v := float64(atoi(m[1]))
			return &v
		}
		return nil
	}

	inst := g.varNum("innodb_buffer_pool_instances")
	gauge(Normal, "buffer pool size", FmtBytes(g.varNum("innodb_buffer_pool_size"))+When(inst != 0, " (%s instances)", Disp(inst)))
	gauge(Normal, "pages total", pages(g.bpPages))
	gauge(Normal, "pages data", pages(g.stat("Innodb_buffer_pool_pages_data")))
	gauge(WarnIf(g.bpPages > 0 && g.freePct() < 1), "pages free", fmt.Sprintf("%s (%s)", FmtNum(g.bpFree), FmtPct(g.freePct())))
	gauge(WarnIf(g.dirtyPct() >= 75), "pages dirty", fmt.Sprintf("%s (%s)", FmtNum(g.bpDirty), FmtPct(g.dirtyPct())))
	gauge(Normal, "pages misc (adaptive hash, locks…)", FmtNum(g.stat("Innodb_buffer_pool_pages_misc")))
	if r != nil {
		gauge(WarnIf(r.hitRatio() < 95), "hit ratio (this interval)", FmtPct(r.hitRatio()))
	}
	total := "n/a"
	if reqs := g.stat("Innodb_buffer_pool_read_requests"); reqs != 0 {
		total = FmtPct(100 - Pct(g.stat("Innodb_buffer_pool_reads"), reqs))
	}
	gauge(Normal, "hit ratio (since start)", total)
	rate("read requests (logical)", "bp_read_requests")
	rate("reads from disk", "bp_reads")
	rate("read-ahead pages", "read_ahead")
	rate("read-ahead evicted unused", "read_ahead_evicted")
	rate("write requests", "bp_write_requests")
	rate("pages flushed", "pages_flushed")
	rate("doublewrite pages", "dblwr_pages")
	rateAs(Bad, "waits for free page", "bp_wait_free", FmtRate) // 빈 페이지를 기다림 = 플러시가 쓰기를 못 따라감

	lsn, ckpt, flushed := lsnOf(lsnRe), lsnOf(ckptRe), lsnOf(flushedRe)
	age := g.checkpointAge
	if lsn != nil {
		gauge(Normal, "log sequence number", strconv.FormatFloat(*lsn, 'f', 0, 64))
		if flushed != nil {
			gauge(Normal, "log not yet flushed", FmtBytes(max(0, *lsn-*flushed)))
		}
		if ckpt != nil {
			v := *lsn - *ckpt
			age = &v
		}
	}
	if age != nil {
		p := Pct(*age, g.redoCapacity)
		gauge(grade(p, 60, 80), "checkpoint age", FmtBytes(*age)+
			When(g.redoCapacity > 0, " (%s of %s redo)", FmtPct(p), FmtBytes(g.redoCapacity)))
	}
	rateBytes("redo written", "log_written")
	rate("redo write requests", "log_write_requests")
	rate("redo log fsyncs", "log_fsyncs")
	rateAs(Warn, "redo log waits (log buffer too small)", "log_waits", FmtRate)
	gauge(WarnIf(g.pendReads+g.pendWrites+g.pendSyncs > 0), "pending reads / writes / fsyncs",
		fmt.Sprintf("%s / %s / %s", Disp(g.pendReads), Disp(g.pendWrites), Disp(g.pendSyncs)))
	gauge(Normal, "pending log writes + fsyncs", Disp(g.stat("Innodb_os_log_pending_writes")+g.stat("Innodb_os_log_pending_fsyncs")))
	rate("data reads", "data_reads")
	rateBytes("data read", "data_read")
	rate("data writes", "data_writes")
	rateBytes("data written", "data_written")
	rate("data fsyncs", "data_fsyncs")
	rate("rows read", "rows_read")
	rate("rows inserted", "rows_inserted")
	rate("rows updated", "rows_updated")
	rate("rows deleted", "rows_deleted")
	rate("row lock waits", "row_lock_waits")
	gauge(WarnIf(g.rowLockCurrent != 0), "row lock waits now", Disp(g.rowLockCurrent))
	gauge(Normal, "row lock wait avg (since start)", FmtMs(g.stat("Innodb_row_lock_time_avg")))
	gauge(grade(OrZero(g.historyLen), 1e5, 1e6), "history list length (undo not yet purged)", OptText(g.historyLen, FmtNum, "n/a"))
	if m := insideRe.FindStringSubmatch(st.innodb["ROW OPERATIONS"]); m != nil {
		gauge(Normal, "queries inside InnoDB / in queue", m[1]+" / "+m[2])
	}
	if m := hashRe.FindStringSubmatch(st.innodb["INSERT BUFFER AND ADAPTIVE HASH INDEX"]); m != nil {
		gauge(Normal, "adaptive hash searches/s (hash / non-hash)", m[1]+" / "+m[2])
	}
	if e := st.innodb["error"]; e != "" {
		gauge(Dim, "SHOW ENGINE INNODB STATUS", e)
	}
	return t
}

// --- I: 파일 I/O ---

func filesTable(st *server, showAll bool) *Table {
	t := &Table{
		Title: baseline,
		Columns: []Column{
			Col("File", 26), Col("Type", 16), NumCol("Total/s", 8), NumCol("Reads/s", 8), NumCol("Read/s", 8), NumCol("rLat", 8),
			NumCol("Writes/s", 8), NumCol("Write/s", 8), NumCol("wLat", 8), NumCol("Fsync/s", 7), NumCol("avgRLat", 8), NumCol("avgWLat", 8),
			Col("Path", 0),
		},
		DefaultSort: Desc(2),
	}
	for _, x := range st.files.Rows {
		f, total, fsyncs := x.Row, fileBytes(x.R), x.R["count_misc"]
		if !showAll && st.files.Ready && total == 0 && fsyncs == 0 {
			continue
		}
		rlat, wlat := readLatency(x.R), writeLatency(x.R)
		tone := WarnIf(max(rlat, wlat) >= 20)
		if max(rlat, wlat) >= 100 {
			tone = Bad
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(f.short()), S(f.kind()), NF(total, FmtBytes), NF(x.R["count_read"], FmtRate), NF(x.R["sum_number_of_bytes_read"], FmtBytes),
				NF(rlat, FmtMs), NF(x.R["count_write"], FmtRate), NF(x.R["sum_number_of_bytes_write"], FmtBytes), NF(wlat, FmtMs),
				NF(fsyncs, FmtRate), NF(readLatency(f.c), FmtMs), NF(writeLatency(f.c), FmtMs), // 누적 평균 (서버 시작 이후)
				S(f.Path),
			},
			Tone: tone, Detail: f.Raw, Title: f.Path,
		})
	}
	if st.files.Ready {
		t.Title = "per-file I/O (performance_schema); latency = time per read/write in this interval" +
			When(!showAll, " (idle files hidden; i = show all)")
	}
	if st.psOff() {
		t.Title = psOff
	}
	return t
}

// --- R: 복제 ---

func replTable(st *server) *Table {
	t := &Table{
		Title: "replication",
		Columns: []Column{
			Col("Kind", 9), Col("Name", 22), Col("Source / Role", 22), Col("State", 24), NumCol("Lag", 7), Col("Position", 40),
			Col("Error / Detail", 0),
		},
		Fixed: true,
	}
	if st.status == nil || st.status.repl == nil {
		return t
	}
	g, repl := newGauges(st.status), st.status.repl
	bits := []string{"role " + g.roleText()}
	if gtid := cmp.Or(g.vars("gtid_mode"), g.vars("gtid_strict_mode")); gtid != "" {
		bits = append(bits, "gtid_mode "+gtid)
	}
	if g.isOn("log_bin") {
		bits = append(bits, "binlog "+g.vars("binlog_format"))
	} else {
		bits = append(bits, "binlog OFF")
	}
	bits = append(bits, "server_id "+g.vars("server_id"))
	if repl.Err != "" {
		bits = append(bits, repl.Err)
	}
	for i := range repl.Channels {
		c := &repl.Channels[i]
		tone, lag, name := WarnIf(OrZero(c.Lag) >= 10), Cell{Text: "NULL", Num: -1}, cmp.Or(c.Name, "(default)")
		if !c.healthy() {
			tone = Bad
		}
		if c.Lag != nil {
			lag = NF(*c.Lag, FmtSecs)
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{S("channel"), S(name), S(c.Source), S("IO " + c.IORunning + " / SQL " + c.SQLRunning), lag, S(c.Position), S(c.Detail)},
			Tone:  tone, Detail: c.Raw, Title: "replica channel " + name,
		})
	}
	for _, m := range repl.Members {
		tone, addr := Bad, fmt.Sprintf("%s:%d", m.Host, m.Port)
		if m.State == "ONLINE" {
			tone = Normal
			if m.Role == "PRIMARY" {
				tone = Good
			}
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{S("GR member"), S(addr + When(m.Local, " *")), S(m.Role), S(m.State), Blank(),
				S(When(m.Version != "", "version %s", m.Version)), S("")},
			Tone: tone, Detail: m.Raw, Title: "group member " + addr,
		})
	}
	if b := repl.Binlog; b != nil {
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{S("binlog"), S(b.Str("File")), S(""), S(fmt.Sprintf("%d replicas connected", repl.Replicas)), Blank(),
				S("pos " + b.Str("Position")), S(OneLine(b.Str("Executed_Gtid_Set")))},
			Detail: b, Title: "binary log status",
		})
	}
	if len(t.Rows) == 0 && repl.Err == "" {
		bits = append(bits, "not a replica, no group replication, no binary log")
	}
	t.Title = strings.Join(bits, " │ ")
	return t
}

// --- P: 상위 쿼리 (statement digest) ---

func digestsTable(st *server, showAll bool) *Table {
	t := &Table{
		Columns: []Column{
			NumCol("Execs/s", 8), NumCol("ms/s", 8), NumCol("AvgLat", 8), NumCol("AvgLock", 8), NumCol("RowsExam", 9), NumCol("RowsSent", 9),
			NumCol("Execs", 8), NumCol("Time", 7), NumCol("Err", 5), NumCol("NoIdx", 6), NumCol("TmpDsk", 6), NumCol("LastRun", 8),
			Col("DB", 12), Col("Query", 0),
		},
		DefaultSort: Desc(7),
	}
	var now time.Time
	if st.status != nil {
		now = st.status.doc.Time("now")
	}
	hidden := 0
	for _, x := range st.digests.Rows {
		q, c := x.Row, x.Row.c
		if !showAll && q.isMonitoring() {
			hidden++
			continue
		}
		if !showAll && st.digests.Ready && x.R["count_star"] == 0 {
			continue
		}
		ago := N(0, "")
		if !now.IsZero() && !q.LastSeen.IsZero() {
			secs := secsBetween(now, q.LastSeen)
			ago = N(-secs, FmtSecs(secs)) // 최근에 실행된 것이 위로 오게 음수로 정렬한다
		}
		avg := func(name string) float64 { return ratio(c[name], c["count_star"]) }
		rate, noIndex := x.R["sum_timer_wait"]/psPerMs, c["sum_no_index_used"]+c["sum_no_good_index_used"]
		noIndexCell := N(Pct(noIndex, c["count_star"]), "")
		if noIndex != 0 {
			noIndexCell = NF(noIndexCell.Num, FmtPct)
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				NF(x.R["count_star"], FmtRate), NF(rate, FmtRate), NF(avg("sum_timer_wait")/psPerMs, FmtMs), NF(avg("sum_lock_time")/psPerMs, FmtMs),
				NF(avg("sum_rows_examined"), FmtNum), NF(avg("sum_rows_sent"), FmtNum), NF(c["count_star"], FmtNum),
				N(c["sum_timer_wait"], FmtSecs(c["sum_timer_wait"]/1e12)), posCell(c["sum_errors"], FmtNum), noIndexCell,
				posCell(c["sum_created_tmp_disk_tables"], FmtNum), ago, S(q.DB), S(q.Text),
			},
			Tone: WarnIf(rate >= 500), Detail: q.Raw, Title: "digest " + q.Digest[:min(16, len(q.Digest))], // 1000ms/s = 연결 하나가 쉬지 않고 실행
		})
	}
	t.Title = "top 200 statement digests by total time (rates appear after the second sample, ≥5s)"
	if st.digests.Ready {
		t.DefaultSort = Desc(1)
		t.Title = "top 200 statement digests by total time; rates over the last interval (min 5s)"
	}
	t.Title += When(hidden > 0, "; %d monitoring/system digests hidden, i = show all", hidden)
	if st.psOff() {
		t.Title = psOff
	}
	return t
}

// --- O: 스키마 ---

func (s *Schema) detail() string {
	const maxTables = 200
	lines := []string{fmt.Sprintf("%-40s %-8s %10s %9s %9s %9s", "table", "engine", "rows", "data", "index", "free")}
	for _, t := range s.Tables[:min(maxTables, len(s.Tables))] {
		lines = append(lines, fmt.Sprintf("%-40s %-8s %10s %9s %9s %9s", t.Name, t.Engine, FmtNum(t.Rows), FmtBytes(t.Data),
			FmtBytes(t.Index), FmtBytes(t.Free)))
	}
	if n := len(s.Tables) - maxTables; n > 0 {
		lines = append(lines, fmt.Sprintf("… %d more", n))
	}
	return strings.Join(lines, "\n")
}

func schemasTable(st *server, showAll bool) *Table {
	t := &Table{
		Columns: []Column{
			Col("Schema", 24), NumCol("Tables", 7), NumCol("Rows", 9), NumCol("Data", 9), NumCol("Index", 9), NumCol("Total", 9),
			NumCol("Free", 9), Col("Engines", 18), Col("Largest table", 0),
		},
		DefaultSort: Desc(5),
	}
	hidden, total := 0, 0.0
	for i := range st.schemas {
		s := &st.schemas[i]
		total += s.Total.size()
		if !showAll && isSystemSchema(s.Name) {
			hidden++
			continue
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(s.Name), NF(float64(len(s.Tables)), FmtNum), NF(s.Total.Rows, FmtNum), NF(s.Total.Data, FmtBytes), NF(s.Total.Index, FmtBytes),
				NF(s.Total.size(), FmtBytes), NF(s.Total.Free, FmtBytes), S(s.Engines),
				S(fmt.Sprintf("%s (%s)", s.Tables[0].Name, FmtBytes(s.Tables[0].size()))),
			},
			Tone: WarnIf(strings.Contains(s.Engines, "MyISAM") && !isSystemSchema(s.Name)),
			Text: s.detail(), Title: "schema " + s.Name + " (largest tables first)",
		})
	}
	t.Title = fmt.Sprintf("%d schemas, %s data + index (row counts are estimates; cached 30s; Enter = tables)%s", len(st.schemas), FmtBytes(total),
		When(hidden > 0, "; %d system schemas hidden, i = show", hidden))
	return t
}

// --- U: 사용자 ---

func usersTable(st *server, showAll bool) *Table {
	t := &Table{
		Columns: []Column{
			Col("User", 20), Col("Client host", 24), NumCol("Conns", 6), NumCol("Active", 6), NumCol("Sleep", 6), NumCol("MaxTime", 8),
			Col("Databases", 0),
		},
		DefaultSort: Desc(2),
	}
	var sessions []*Session
	for i := range st.sessions {
		if s := &st.sessions[i]; showAll || !isSystemUser(s.User) {
			sessions = append(sessions, s)
		}
	}
	for _, u := range groupUsers(sessions) {
		maxSecs := N(u.MaxSecs, "")
		if u.Active > 0 {
			maxSecs = NF(u.MaxSecs, FmtSecs)
		}
		lines := make([]string, len(u.Sessions))
		for i, o := range u.Sessions {
			lines[i] = fmt.Sprintf("%8d  %-10s %7s  %-16s %s", o.ID, o.Command, FmtSecs(o.Secs), o.DB, o.Info)
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{S(u.User), S(u.Host), countCell(len(u.Sessions)), countCell(u.Active), countCell(u.Sleeping), maxSecs, S(u.DBs)},
			Tone:  WarnIf(u.MaxSecs >= 10), Text: strings.Join(lines, "\n"), Title: u.User + "@" + u.Host + " threads",
		})
	}
	t.Title = fmt.Sprintf("%d connections from %d user@host pairs%s", len(sessions), len(t.Rows),
		When(!showAll, " (system threads hidden; i = show)"))
	return t
}
