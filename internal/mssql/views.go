package mssql

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"dbtop/internal/core"
	. "dbtop/internal/grid" // 셀과 포맷 함수를 짧게 쓴다
)

// 서버 상태를 범용 테이블로 바꾼다. 같은 테이블이 TUI와 batch(TSV) 출력 양쪽에 쓰인다.

func fmtKB(v float64) string { return FmtBytes(v * 1024) }

func fmt0(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) }

// header는 모든 모드 위에 표시되는 서버 정보, 처리량, 자원이다.
func header(s core.Server) []string {
	st := s.(*server)
	if st.status == nil {
		return []string{st.Name + ": waiting for first sample…"}
	}
	g := newGauges(st.status)
	lines := []string{fmt.Sprintf("%s │ SQL Server %s %s │ %s │ up %s │ cpus %s │ conns %s (sessions %s, active %s) │ mem %s/%s (%s)",
		g.host, g.version, g.edition, g.roleAG(), FmtSecs(g.uptime), Disp(g.cpus), FmtNum(g.conns), FmtNum(g.sessions),
		FmtNum(g.active), fmtKB(g.totalKB), fmtKB(g.targetKB), FmtPct(g.memPct()))}
	r := st.rates()
	if r == nil {
		return append(lines, "collecting baseline for rates…")
	}
	per := func(k string) string { return FmtRate(r.per(k)) }
	return append(lines,
		fmt.Sprintf("batch/s %s │ trans/s %s (write %s) │ compiles/s %s recompiles/s %s │ logins/s %s │ errors/s %s │ attention/s %s",
			per("batch"), per("trans"), per("write_trans"), per("compiles"), per("recompiles"), per("logins"), per("errors"), per("attention")),
		fmt.Sprintf("cpu %s │ runnable %s workers %s pending io %s │ blocked %s open tran %s │ lock waits/s %s deadlocks/s %s │ grants pending %s",
			g.cpuText(), Disp(g.runnable), Disp(g.workers), Disp(g.pendingIO), Disp(g.blocked), Disp(g.openTran),
			per("lock_waits"), per("deadlocks"), Disp(g.grantsPending)),
		fmt.Sprintf("PLE %s hit %s │ pages/s rd %s wr %s lazy %s │ io r %s/s %s w %s/s %s │ log flush/s %s │ waits %sms/s%s",
			FmtNum(g.ple), FmtPct(g.hitRatio), per("page_reads"), per("page_writes"), per("lazy_writes"),
			FmtBytes(r.io("bytes_read")), FmtMs(r.readLatency()), FmtBytes(r.io("bytes_written")), FmtMs(r.writeLatency()),
			per("log_flushes"), FmtRate(r.waitMs), When(r.topWait != "", " top %s", r.topWait)))
}

func build(mode byte, s core.Server, showIdle bool) *Table {
	st := s.(*server)
	switch mode {
	case Queries:
		return queriesTable(st, showIdle)
	case Transactions:
		return txnsTable(st)
	case Locks:
		return locksTable(st)
	case Waits:
		return waitsTable(st, showIdle)
	case Status:
		return statusTable(st)
	case Buffers:
		return buffersTable(st)
	case Replication:
		return replTable(st)
	case IO:
		return filesTable(st, showIdle)
	case PlanCache:
		return planCacheTable(st, showIdle)
	}
	return databasesTable(st)
}

// --- A: 전체 서버 ---

func overviewHeader(servers []core.Server) []string {
	var up int
	var down []string
	var batch, conns, blocked float64
	var maxLag *float64
	for _, s := range servers {
		st := s.(*server)
		if l := st.repl.localLag(); l != nil && (maxLag == nil || *l > *maxLag) {
			maxLag = l
		}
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
		blocked += g.blocked
		if r := st.rates(); r != nil {
			batch += r.per("batch")
		}
	}
	waiting := len(servers) - up - len(down)
	lines := []string{fmt.Sprintf("%d servers │ %d up │ %d down%s │ total batch/s %s │ conns %s │ blocked %s │ max AG lag %s",
		len(servers), up, len(down), When(waiting > 0, " │ %d connecting", waiting), FmtRate(batch), FmtNum(conns), Disp(blocked),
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
			Col("Server", 28), Col("Role", 14), Col("Version", 17), NumCol("Up", 7), NumCol("Conns", 6), NumCol("Batch/s", 8),
			NumCol("Trans/s", 8), NumCol("CPU%", 5), NumCol("Run", 4), NumCol("Blk", 4), NumCol("PLE", 7), NumCol("rLat", 7),
			NumCol("wLat", 7), NumCol("Wait/s", 7), NumCol("Lag", 6), Col("Status", 0),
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
		g, lag := newGauges(st.status), st.repl.localLag()
		if st.Err == "" && (g.blocked > 0 || OrZero(lag) >= 10 || g.grantsPending > 0) {
			tone = Warn
		}
		var batch, trans, rlat, wlat, waits *float64
		if r := st.rates(); r != nil {
			v := [...]float64{r.per("batch"), r.per("trans"), r.readLatency(), r.writeLatency(), r.waitMs}
			batch, trans, rlat, wlat, waits = &v[0], &v[1], &v[2], &v[3], &v[4]
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(st.Name), S(g.roleAG()), S(g.version), NF(g.uptime, FmtSecs), NF(g.conns, FmtNum), Opt(batch, FmtRate),
				Opt(trans, FmtRate), Opt(g.cpuSQL, fmt0), NF(g.runnable, Disp), NF(g.blocked, Disp), NF(g.ple, FmtNum),
				Opt(rlat, FmtMs), Opt(wlat, FmtMs), Opt(waits, FmtRate), Opt(lag, FmtSecs), S(text),
			},
			Tone: tone, Title: "server " + st.Name, Server: i, Detail: st.status.Without("waits"), // 큰 항목은 뺀다
		})
	}
	return t
}

// --- Q: 요청 목록 ---

func idCell(id int64) Cell { return N(float64(id), strconv.FormatInt(id, 10)) }

// countCell은 0이면 빈칸으로 보여 준다.
func countCell(n int64) Cell { return N(float64(n), When(n != 0, "%d", n)) }

func waitCell(s *Session) Cell {
	if s.WaitType == "" {
		return N(s.WaitMs, "")
	}
	return NF(s.WaitMs, FmtMs)
}

func killTarget(spid int64, what string) *KillTarget {
	if spid <= 0 {
		return nil
	}
	return &KillTarget{ID: spid, What: what}
}

func queriesTable(st *server, showAll bool) *Table {
	t := &Table{
		Columns: []Column{
			NumCol("SPID", 5), NumCol("Time", 7), Col("Status", 10), Col("Command", 14), Col("DB", 12), Col("Login", 14), Col("Host", 12),
			Col("Program", 16), Col("Wait", 16), NumCol("WaitMs", 8), NumCol("Blk", 4), NumCol("CPU", 6), NumCol("Reads", 7),
			NumCol("Tr", 2), Col("SQL", 0),
		},
		DefaultSort: Desc(1),
	}
	hidden := 0
	for i := range st.sessions {
		o := &st.sessions[i]
		if !showAll && o.isBackground() {
			hidden++
			continue
		}
		tone := Normal
		switch {
		case o.BlockedBy > 0:
			tone = Bad
		case o.Active && o.Secs >= 10:
			tone = Warn
		case !o.Active || !o.UserProcess:
			tone = Dim
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				idCell(o.SPID), NF(o.Secs, FmtSecs), S(o.Status), S(o.Command), S(o.DB), S(o.Login), S(o.Host), S(o.Program),
				S(o.WaitType), waitCell(o), countCell(o.BlockedBy), NF(o.CPUMs, FmtNum), NF(o.LogicalReads, FmtNum),
				countCell(o.OpenTran), S(o.Text),
			},
			Tone: tone, Detail: o.Raw, Title: fmt.Sprintf("session %d", o.SPID), Kill: killTarget(o.SPID, "session"),
		})
	}
	what := "requests"
	if showAll {
		what = "sessions"
	}
	t.Title = fmt.Sprintf("%d %s%s", len(t.Rows), what, When(hidden > 0, " (%d background/idle hidden; i = show)", hidden))
	return t
}

// --- T: 트랜잭션 ---

func txnsTable(st *server) *Table {
	t := &Table{
		Columns: []Column{
			NumCol("SPID", 5), NumCol("TxnID", 10), Col("State", 6), Col("TxnState", 9), NumCol("Open", 7), NumCol("Idle", 7),
			NumCol("Log", 7), Col("DBs", 14), Col("Isolation", 15), Col("Login", 14), Col("Host", 12), Col("Program", 16),
			Col("Name", 12), Col("SQL", 0),
		},
		DefaultSort: Desc(4),
	}
	idle := 0
	for i := range st.txns {
		x := &st.txns[i]
		state, idleSecs := "ACTIVE", N(x.IdleSecs, "")
		if !x.Active {
			idle++
			state, idleSecs = "IDLE", NF(x.IdleSecs, FmtSecs)
		}
		tone := WarnIf(x.OpenSecs >= 5)
		if x.OpenSecs >= 30 {
			tone = Bad
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				idCell(x.SPID), idCell(x.TxnID), S(state), S(x.State), NF(x.OpenSecs, FmtSecs), idleSecs, NF(x.LogBytes, FmtBytes),
				S(x.DBs), S(x.Isolation), S(x.Login), S(x.Host), S(x.Program), S(x.Name), S(x.Text),
			},
			Tone: tone, Detail: x.Raw, Title: fmt.Sprintf("transaction %d (session %d)", x.TxnID, x.SPID),
			Kill: killTarget(x.SPID, "transaction"),
		})
	}
	t.Title = fmt.Sprintf("%d open transactions, %d idle in transaction (k = kill session, rolls back)", len(t.Rows), idle)
	return t
}

// --- L: 블로킹 체인 ---

func locksTable(st *server) *Table {
	t := &Table{Columns: []Column{
		Col("SPID", 10), NumCol("BlkBy", 5), NumCol("Blocking", 8), NumCol("Time", 7), Col("Status", 10), Col("Wait", 14),
		NumCol("WaitMs", 8), Col("Mode", 5), Col("Resource", 24), Col("DB", 12), Col("Login", 14), Col("Host", 12), Col("SQL", 0),
	}}
	heads := 0
	for _, b := range blockingChains(st.sessions) {
		o := &st.sessions[b.Index]
		spid, tone := idCell(o.SPID), WarnIf(o.WaitMs >= 5000)
		if b.Depth == 0 {
			tone = Bad // 체인의 머리: 원인
			if b.Blocking > 0 {
				heads++
			}
		} else {
			spid.Text = strings.Repeat("  ", b.Depth) + "└ " + spid.Text
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				spid, countCell(o.BlockedBy), countCell(int64(b.Blocking)), NF(o.Secs, FmtSecs), S(o.Status), S(o.WaitType), waitCell(o),
				S(o.LockMode), S(o.WaitResource), S(o.DB), S(o.Login), S(o.Host), S(o.Text),
			},
			Tone: tone, Detail: o.Raw, Title: fmt.Sprintf("session %d", o.SPID), Kill: killTarget(o.SPID, "session"),
		})
	}
	t.Title = fmt.Sprintf("%d sessions in %d blocking chains (head blocker first)", len(t.Rows), heads)
	if r := st.rates(); r != nil {
		t.Title += fmt.Sprintf(" │ lock waits/s %s │ deadlocks/s %s", FmtRate(r.per("lock_waits")), FmtRate(r.per("deadlocks")))
	}
	return t
}

// --- W: 대기 통계 ---

func ratio(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return a / b
}

func waitsTable(st *server, showAll bool) *Table {
	t := &Table{
		Title: "wait statistics (sys.dm_os_wait_stats)",
		Columns: []Column{
			Col("Wait type", 36), Col("Category", 13), NumCol("ms/s", 9), NumCol("Now%", 6), NumCol("Waits/s", 8), NumCol("AvgWait", 9),
			NumCol("Signal%", 8), NumCol("TotalTime", 10), NumCol("Total%", 7), NumCol("Waits", 9),
		},
		DefaultSort: Desc(2),
	}
	if st.status == nil {
		return t
	}
	dt := 0.0 // 0이면 아직 비교할 표본이 없다
	if r := st.rates(); r != nil {
		dt = r.dt
	}
	type entry struct {
		name   string
		total  waitStat
		change waitStat // 이전 표본 이후
	}
	var entries []entry
	var sumTotal, sumNow float64
	for _, name := range st.status.Doc("waits").Keys() {
		if !showAll && isBenignWait(name) {
			continue
		}
		e := entry{name: name, total: waitOf(st.status, name)}
		if st.prev.Get("waits", name) != nil { // 처음 보는 대기는 기준값이 없으므로 0
			p := waitOf(st.prev, name)
			e.change = waitStat{max(0, e.total.tasks-p.tasks), max(0, e.total.ms-p.ms), max(0, e.total.signal-p.signal)}
		}
		sumTotal += e.total.ms
		sumNow += e.change.ms
		entries = append(entries, e)
	}
	sumRate := ratio(sumNow, dt)
	slices.SortStableFunc(entries, func(a, b entry) int {
		return cmp.Or(cmp.Compare(b.total.ms, a.total.ms), cmp.Compare(a.name, b.name))
	})
	for _, e := range entries {
		rate, avg, signal := ratio(e.change.ms, dt), ratio(e.change.ms, e.change.tasks), Pct(e.change.signal, e.change.ms)
		if e.change.tasks == 0 {
			avg = ratio(e.total.ms, e.total.tasks)
		}
		if e.change.ms == 0 {
			signal = Pct(e.total.signal, e.total.ms)
		}
		tone := WarnIf(strings.HasPrefix(e.name, "LCK_"))
		if rate == 0 {
			tone = Dim
		}
		t.Rows = append(t.Rows, Row{Tone: tone, Cells: []Cell{
			S(e.name), S(waitCategory(e.name)), NF(rate, FmtRate), NF(Pct(rate, sumRate), FmtPct), NF(ratio(e.change.tasks, dt), FmtRate),
			NF(avg, FmtMs), NF(signal, FmtPct), N(e.total.ms, FmtSecs(e.total.ms/1000)), NF(Pct(e.total.ms, sumTotal), FmtPct),
			NF(e.total.tasks, FmtNum),
		}})
	}
	t.Title = fmt.Sprintf("%s ms waited per second across %d wait types%s", FmtRate(sumRate), len(entries),
		When(!showAll, " (benign waits hidden; i = show all)"))
	return t
}

// --- S: 시간별 상태 ---

// statusRow는 S 모드의 한 줄이다. 이력이 길어도 원본 표본을 붙잡지 않게 미리 만들어 둔다.
func statusRow(at time.Time, r *rates, g gauges) Row {
	per := func(k string) Cell { return NF(r.per(k), FmtRate) }
	return Row{Tone: WarnIf(g.blocked > 0 || r.per("deadlocks") > 0), Cells: []Cell{
		S(at.Format("15:04:05")), per("batch"), per("trans"), per("compiles"), per("recompiles"), per("logins"),
		NF(g.conns, FmtNum), NF(g.active, FmtNum), NF(g.blocked, Disp), NF(g.runnable, Disp), Opt(g.cpuSQL, fmt0), NF(g.ple, FmtNum),
		per("page_reads"), per("page_writes"), per("lock_waits"), per("deadlocks"),
		NF(r.io("bytes_read"), FmtBytes), NF(r.io("bytes_written"), FmtBytes), NF(r.readLatency(), Fmt1), NF(r.writeLatency(), Fmt1),
		NF(r.waitMs, FmtRate),
	}}
}

func statusTable(st *server) *Table {
	return &Table{
		Title: "one row per refresh, newest first; rates are per second",
		Columns: []Column{
			Col("Time", 8), NumCol("batch", 7), NumCol("trans", 7), NumCol("comp", 6), NumCol("recmp", 6), NumCol("login", 6),
			NumCol("conn", 5), NumCol("act", 4), NumCol("blk", 4), NumCol("runq", 4), NumCol("cpu", 4), NumCol("PLE", 6), NumCol("pgRd", 6),
			NumCol("pgWr", 6), NumCol("lkWt", 6), NumCol("dlck", 5), NumCol("ioR/s", 7), NumCol("ioW/s", 7), NumCol("rLat", 6),
			NumCol("wLat", 6), NumCol("waitms", 7),
		},
		Rows: slices.Clone(st.history), Fixed: true,
	}
}

// --- B: 메모리 / 버퍼 풀 ---

func buffersTable(st *server) *Table {
	t := &Table{
		Title:   "memory, buffer pool and top memory clerks",
		Columns: []Column{Col("Metric", 40), NumCol("Value", 30), NumCol("Rate", 14)},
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
	rate := func(name, counter string) {
		if r == nil {
			row(Normal, name, "", "")
			return
		}
		v := r.per(counter)
		// lazy writer가 일함 = 버퍼 풀 메모리 압박
		row(WarnIf(counter == "lazy_writes" && v > 20), name, "", FmtRate(v)+"/s")
	}
	badIf := func(bad, warn bool) Tone {
		if bad {
			return Bad
		}
		return WarnIf(warn)
	}
	kb := func(counter string) string { return fmtKB(g.counter(counter)) }
	pages := func(counter string) string { return FmtBytes(g.counter(counter) * 8192) }
	mem := func(key string) string { return fmtKB(st.status.Num("mem", key)) }
	osState, longest := st.status.Str("mem", "sys_state"), g.counter("longest_txn_secs")

	gauge(Normal, "target server memory", fmtKB(g.targetKB))
	gauge(Normal, "total server memory", fmt.Sprintf("%s (%s of target)", fmtKB(g.totalKB), FmtPct(g.memPct())))
	gauge(Normal, "process physical memory", mem("process_kb"))
	gauge(WarnIf(strings.Contains(strings.ToLower(osState), "low")), "OS memory available", mem("sys_avail_kb")+" of "+mem("sys_total_kb"))
	if osState != "" {
		gauge(Normal, "OS memory state", osState)
	}
	gauge(Normal, "database pages (buffer pool)", pages("db_pages"))
	gauge(Normal, "stolen server memory", kb("stolen_kb"))
	gauge(Normal, "free memory", kb("free_kb"))
	gauge(Normal, "plan cache", pages("plan_cache_pages"))
	gauge(badIf(g.ple < 60, g.ple < 300), "page life expectancy", FmtNum(g.ple)+" s")
	gauge(WarnIf(g.hitRatio < 95), "buffer cache hit ratio", FmtPct(g.hitRatio))
	gauge(Normal, "granted workspace memory", kb("workspace_kb"))
	gauge(Normal, "memory grants outstanding", Disp(g.counter("grants_outstanding")))
	gauge(badIf(g.grantsPending > 0, false), "memory grants pending", Disp(g.grantsPending))
	gauge(Normal, "tempdb free space", kb("tempdb_free_kb"))
	gauge(Normal, "version store size", kb("version_store_kb"))
	gauge(WarnIf(longest >= 60), "longest running transaction", FmtSecs(longest))
	rate("page lookups", "page_lookups")
	rate("page reads", "page_reads")
	rate("readahead pages", "readahead_pages")
	rate("page writes", "page_writes")
	rate("checkpoint pages", "checkpoint_pages")
	rate("lazy writes", "lazy_writes")
	rate("full scans", "full_scans")
	rate("index searches", "index_searches")
	rate("page splits", "page_splits")
	rate("forwarded records", "forwarded")
	rate("worktables created", "worktables")
	for _, c := range st.clerks {
		gauge(Dim, "clerk "+c.Str("type"), fmtKB(c.Num("kb")))
	}
	return t
}

// --- R: Always On ---

func replTone(m *ReplicaDB) Tone {
	switch {
	case m.Health != "" && m.Health != "HEALTHY", m.Suspended, m.Connected == "DISCONNECTED":
		return Bad
	case OrZero(m.Lag) >= 10:
		return Warn
	case m.Role == "PRIMARY":
		return Good
	}
	return Normal
}

func replTable(st *server) *Table {
	t := &Table{Title: "availability groups", Columns: []Column{
		Col("AG", 12), Col("Replica (* = this)", 24), Col("Role", 9), Col("Database", 16), Col("Sync state", 16), Col("Health", 11),
		Col("Mode", 5), NumCol("SendQ", 7), NumCol("SendRate", 9), NumCol("RedoQ", 7), NumCol("RedoRate", 9), Col("Last commit", 14),
		NumCol("Lag", 7),
	}}
	if st.repl == nil {
		return t
	}
	if st.repl.Err != "" {
		t.Title = "not available: " + st.repl.Err
		return t
	}
	perSec := func(v float64) string { return fmtKB(v) + "/s" }
	groups := map[string]bool{}
	for i := range st.repl.Rows {
		m := &st.repl.Rows[i]
		groups[m.AG] = true
		mode, commit := "", ""
		if strings.HasPrefix(m.AvailMode, "SYNC") {
			mode = "SYNC"
		} else if m.AvailMode != "" {
			mode = "ASYNC"
		}
		if !m.LastCommit.IsZero() {
			commit = m.LastCommit.Format("01-02 15:04:05")
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(m.AG), S(m.Replica + When(m.Local, " *")), S(m.Role), S(m.DB), S(m.SyncState + When(m.Suspended, " (SUSPENDED)")),
				S(m.Health), S(mode), NF(m.SendQueue, fmtKB), NF(m.SendRate, perSec), NF(m.RedoQueue, fmtKB), NF(m.RedoRate, perSec),
				S(commit), Opt(m.Lag, FmtSecs),
			},
			Tone: replTone(m), Detail: m.Raw, Title: m.Replica + " / " + m.DB,
		})
	}
	t.Title = fmt.Sprintf("availability groups %s │ %d replica databases",
		strings.Join(slices.Sorted(maps.Keys(groups)), ", "), len(t.Rows))
	return t
}

// --- I: 파일 I/O ---

func filesTable(st *server, showAll bool) *Table {
	t := &Table{
		Title: "collecting baseline… (rates appear after the second sample)",
		Columns: []Column{
			Col("Database", 14), Col("File", 16), Col("Type", 4), NumCol("Total/s", 8), NumCol("Reads/s", 8), NumCol("Read/s", 8),
			NumCol("rLat", 8), NumCol("Writes/s", 8), NumCol("Write/s", 8), NumCol("wLat", 8), NumCol("avgRLat", 8), NumCol("avgWLat", 8),
			NumCol("Size", 8), Col("Path", 0),
		},
		DefaultSort: Desc(3),
	}
	for _, x := range st.files.Rows {
		total := fileBytes(x)
		if !showAll && st.files.Ready && total == 0 {
			continue
		}
		f := x.Row
		rlat, wlat := readLatency(x.R), writeLatency(x.R)
		tone := WarnIf(max(rlat, wlat) >= 20)
		if max(rlat, wlat) >= 100 {
			tone = Bad
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(f.DB), S(f.File), S(f.Kind), NF(total, FmtBytes), NF(x.R["num_of_reads"], FmtRate), NF(x.R["num_of_bytes_read"], FmtBytes),
				NF(rlat, FmtMs), NF(x.R["num_of_writes"], FmtRate), NF(x.R["num_of_bytes_written"], FmtBytes), NF(wlat, FmtMs),
				NF(readLatency(f.c), FmtMs), NF(writeLatency(f.c), FmtMs), // 누적 평균 (서버 시작 이후)
				NF(f.Size, FmtBytes), S(f.Path),
			},
			Tone: tone, Detail: f.Raw, Title: f.DB + " / " + f.File,
		})
	}
	if st.files.Ready {
		t.Title = "per-file I/O; latency = io stall per read/write in this interval" + When(!showAll, " (idle files hidden; i = show all)")
	}
	return t
}

// --- P: 플랜 캐시 상위 쿼리 ---

func planCacheTable(st *server, showAll bool) *Table {
	t := &Table{
		Title: "top 200 query hashes by total CPU (rates appear after the second sample, ≥5s)",
		Columns: []Column{
			NumCol("Execs/s", 8), NumCol("CPUms/s", 8), NumCol("AvgCPU", 8), NumCol("AvgDur", 8), NumCol("AvgReads", 9), NumCol("Execs", 8),
			NumCol("CPU", 7), NumCol("Plans", 5), NumCol("LastRun", 8), Col("DB", 12), Col("SQL", 0),
		},
		DefaultSort: Desc(6),
	}
	now := st.status.Time("now")
	for _, x := range st.queries.Rows {
		if !showAll && st.queries.Ready && x.R["execs"] == 0 {
			continue
		}
		q, c, cpuMs := x.Row, x.Row.c, x.R["cpu_us"]/1000
		ago := N(0, "")
		if !now.IsZero() && !q.LastExec.IsZero() {
			// 최근에 실행된 것이 위로 오게 음수로 정렬한다. last_execution_time이 조금 늦을 수 있어 표시는 0부터다.
			secs := now.Sub(q.LastExec).Seconds()
			ago = N(-secs, FmtSecs(max(0, secs)))
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				NF(x.R["execs"], FmtRate), NF(cpuMs, FmtRate), NF(ratio(c["cpu_us"], c["execs"])/1000, FmtMs),
				NF(ratio(c["elapsed_us"], c["execs"])/1000, FmtMs), NF(ratio(c["logical_reads"], c["execs"]), FmtNum), NF(c["execs"], FmtNum),
				N(c["cpu_us"], FmtSecs(c["cpu_us"]/1e6)), idCell(q.Plans), ago, S(q.DB), S(q.Text),
			},
			Tone: WarnIf(cpuMs >= 500), Detail: q.Raw, Title: "query_hash " + q.hash, // 1000ms/s = 코어 1개를 꽉 채움
		})
	}
	if st.queries.Ready {
		t.Title = "top 200 query hashes by total CPU; rates over the last interval (min 5s)" + When(!showAll, " (idle hidden; i = show all)")
		t.DefaultSort = Desc(1)
	}
	return t
}

// --- D: 데이터베이스 ---

func databasesTable(st *server) *Table {
	t := &Table{
		Columns: []Column{
			Col("Database", 0), Col("State", 10), Col("Recovery", 8), NumCol("Compat", 6), NumCol("Data", 9), NumCol("Log", 9),
			NumCol("LogUsed", 7), NumCol("Files", 5), Col("Log reuse wait", 20), NumCol("FullBkp", 8), NumCol("LogBkp", 8),
		},
		DefaultSort: Desc(4),
	}
	now := st.status.Time("now")
	age := func(at time.Time) Cell {
		if at.IsZero() {
			return N(1e12, "never")
		}
		return NF(now.Sub(at).Seconds(), FmtSecs)
	}
	total := 0.0
	for i := range st.dbs {
		d := &st.dbs[i]
		total += d.DataSize + d.LogSize
		tone := WarnIf(OrZero(d.LogUsedPct) >= 80)
		if d.State != "ONLINE" {
			tone = Bad
		}
		logBackup := S("") // SIMPLE 복구 모델에는 로그 백업이 없다
		if d.Recovery != "SIMPLE" {
			logBackup = age(d.LastLog)
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(d.Name), S(d.State), S(d.Recovery), idCell(d.Compat), NF(d.DataSize, FmtBytes), NF(d.LogSize, FmtBytes),
				Opt(d.LogUsedPct, FmtPct), idCell(d.Files), S(d.LogReuseWait), age(d.LastFull), logBackup,
			},
			Tone: tone, Detail: d.Raw, Title: "database " + d.Name,
		})
	}
	t.Title = fmt.Sprintf("%d databases, %s allocated (data + log); backup columns = age", len(st.dbs), FmtBytes(total))
	return t
}
