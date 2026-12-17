package oracle

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"dbtop/internal/core"
	. "dbtop/internal/grid" // 셀과 포맷 함수를 짧게 쓴다
)

// 서버 상태를 범용 테이블로 바꾼다. 같은 테이블이 TUI와 batch(TSV) 출력 양쪽에 쓰인다.

func fmt0(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) }
func fmt2(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

// readEvents는 블록 하나를 읽는 대기다. 평균이 디스크 읽기 지연에 가깝다.
var readEvents = []string{"db file sequential read", "cell single block physical read"}

// header는 모든 모드 위에 표시되는 서버 정보, 처리량, 자원이다.
func header(s core.Server) []string {
	st := s.(*server)
	if st.status == nil {
		return []string{st.Name + ": waiting for first sample…"}
	}
	g := newGauges(st.status)
	lines := []string{fmt.Sprintf("%s │ Oracle %s │ %s │ %s%s │ up %s │ cpus %s │ sessions %s%s (active %s) │ SGA %s PGA %s",
		g.instance, g.version, g.name, g.roleMode(), When(g.container != "", " in %s", g.container), FmtSecs(g.uptime), Disp(g.cpus),
		FmtNum(g.sessions), When(g.sessionMax != nil, "/%s", FmtNum(OrZero(g.sessionMax))), FmtNum(g.active), FmtBytes(g.sga), FmtBytes(g.pga))}
	r := st.rates()
	if r == nil {
		return append(lines, "collecting baseline for rates…")
	}
	per := func(k string) string { return FmtRate(r.per(k)) }
	return append(lines,
		fmt.Sprintf("exec/s %s │ commits/s %s rollbacks/s %s │ calls/s %s │ parses/s %s (hard %s) │ logons/s %s │ redo/s %s │ log sync %s",
			per("execute count"), per("user commits"), per("user rollbacks"), per("user calls"), per("parse count (total)"),
			per("parse count (hard)"), per("logons cumulative"), FmtBytes(r.per("redo size")), OptText(r.avgWait("log file sync"), FmtMs, "-")),
		fmt.Sprintf("avg active sessions %s (cpu %s) │ host cpu %s │ blocked %s open txns %s │ enqueue waits/s %s deadlocks/s %s",
			fmt2(r.avgSessions("DB time")), fmt2(r.avgSessions("DB CPU")), OptText(r.hostCPU(), FmtPct, "n/a"), Disp(g.blocked), Disp(g.txns),
			per("enqueue waits"), per("enqueue deadlocks")),
		fmt.Sprintf("buffer hit %s │ gets/s %s │ io r %s/s %s w %s/s │ waits %sms/s%s",
			OptText(r.hitRatio(), FmtPct, "-"), per("session logical reads"), FmtBytes(r.per("physical read total bytes")),
			OptText(r.avgWait(readEvents...), FmtMs, "-"), FmtBytes(r.per("physical write total bytes")),
			FmtRate(r.waitMs), When(r.topWait != "", " top %s", r.topWait)))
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
	case TopSQL:
		return topSQLTable(st, showIdle)
	}
	return spacesTable(st)
}

// --- A: 전체 서버 ---

func (s *server) lag() *float64 {
	if s.repl == nil {
		return nil
	}
	return s.repl.Lag
}

func overviewHeader(servers []core.Server) []string {
	var up int
	var down []string
	var execs, sessions, blocked float64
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
		if l := st.lag(); l != nil && (maxLag == nil || *l > *maxLag) {
			maxLag = l
		}
		g := newGauges(st.status)
		sessions += g.sessions
		blocked += g.blocked
		if r := st.rates(); r != nil {
			execs += r.per("execute count")
		}
	}
	waiting := len(servers) - up - len(down)
	lines := []string{fmt.Sprintf("%d servers │ %d up │ %d down%s │ total exec/s %s │ sessions %s │ blocked %s │ max apply lag %s",
		len(servers), up, len(down), When(waiting > 0, " │ %d connecting", waiting), FmtRate(execs), FmtNum(sessions), Disp(blocked),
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
			Col("Server", 28), Col("Instance", 10), Col("Role", 16), Col("Version", 9), NumCol("Up", 7), NumCol("Sess", 5), NumCol("Act", 4),
			NumCol("AAS", 6), NumCol("CPU%", 5), NumCol("Exec/s", 8), NumCol("Commit/s", 8), NumCol("Blk", 4), NumCol("rLat", 7),
			NumCol("LogSync", 7), NumCol("Lag", 6), Col("Status", 0),
		},
	}
	for i, s := range servers {
		st := s.(*server)
		tone, text := Normal, "ok"
		if st.Err != "" {
			tone, text = Bad, "DOWN: "+strings.ReplaceAll(st.Err, "server query failed: ", "")
		}
		if st.status == nil {
			if st.Err == "" {
				tone, text = Dim, "connecting…"
			}
			cells := []Cell{S(st.Name), S(""), S(""), S("")}
			for len(cells) < len(t.Columns)-1 {
				cells = append(cells, Blank())
			}
			t.Rows = append(t.Rows, Row{Cells: append(cells, S(text)), Tone: tone, Server: i})
			continue
		}
		g, lag := newGauges(st.status), st.lag()
		if st.Err == "" && (g.blocked > 0 || OrZero(lag) >= 10) {
			tone = Warn
		}
		var aas, cpu, execs, commits, rlat, sync *float64
		if r := st.rates(); r != nil {
			v := [...]float64{r.avgSessions("DB time"), r.per("execute count"), r.per("user commits")}
			aas, execs, commits = &v[0], &v[1], &v[2]
			cpu, rlat, sync = r.hostCPU(), r.avgWait(readEvents...), r.avgWait("log file sync")
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(st.Name), S(g.instance), S(g.roleMode()), S(g.version), NF(g.uptime, FmtSecs), NF(g.sessions, FmtNum), NF(g.active, FmtNum),
				Opt(aas, fmt2), Opt(cpu, fmt0), Opt(execs, FmtRate), Opt(commits, FmtRate), NF(g.blocked, Disp), Opt(rlat, FmtMs),
				Opt(sync, FmtMs), Opt(lag, FmtSecs), S(text),
			},
			Tone: tone, Title: "server " + st.Name, Server: i, Detail: st.status.Without("waits"), // 큰 항목은 뺀다
		})
	}
	return t
}

// --- Q: 세션 목록 ---

func idCell(id int64) Cell { return N(float64(id), strconv.FormatInt(id, 10)) }

// countCell은 0이면 빈칸으로 보여 준다.
func countCell(n float64) Cell { return N(n, When(n != 0, "%s", FmtNum(n))) }

func (s *Session) killTarget() *KillTarget {
	if s.Background || s.SID <= 0 {
		return nil // 서버 프로세스를 종료하면 인스턴스가 내려갈 수 있다
	}
	return &KillTarget{ID: s.SID, What: "session", Data: killData{s.Serial, s.Inst}}
}

func (s *Session) title() string { return fmt.Sprintf("session %d,%d", s.SID, s.Serial) }

func queriesTable(st *server, showAll bool) *Table {
	t := &Table{
		Columns: []Column{
			NumCol("SID", 5), NumCol("Serial", 6), NumCol("Time", 7), Col("Status", 8), Col("User", 14), Col("PDB", 10), Col("Machine", 14),
			Col("Program", 16), Col("Cmd", 9), Col("Wait", 24), NumCol("WaitMs", 8), NumCol("Blk", 5), NumCol("Gets", 7), NumCol("PGA", 7),
			Col("Tx", 2), Col("SQL_ID", 13), Col("SQL", 0),
		},
		DefaultSort: Desc(2),
	}
	hidden := 0
	for i := range st.sessions {
		o := &st.sessions[i]
		if !showAll && o.isIdle() {
			hidden++
			continue
		}
		tone := Normal
		switch {
		case o.isBlocked(), o.Status == "KILLED":
			tone = Bad
		case o.isIdle():
			tone = Dim
		case o.Secs >= 10:
			tone = Warn
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				idCell(o.SID), idCell(o.Serial), NF(o.Secs, FmtSecs), S(o.Status), S(o.User), S(o.PDB), S(o.Machine), S(o.Program),
				S(o.Command), S(o.Wait), Opt(o.WaitMs, FmtMs), N(float64(o.BlockedBy), o.Blocker), NF(o.Reads, FmtNum), NF(o.PGA, FmtBytes),
				S(When(o.InTxn, "Y")), S(o.SQLID), S(o.Text),
			},
			Tone: tone, Detail: o.Raw, Title: o.title(), Kill: o.killTarget(),
		})
	}
	what := "active sessions"
	if showAll {
		what = "sessions"
	}
	t.Title = fmt.Sprintf("%d %s%s", len(t.Rows), what, When(hidden > 0, " (%d idle hidden; i = show)", hidden))
	return t
}

// --- T: 트랜잭션 ---

func txnsTable(st *server) *Table {
	t := &Table{
		Columns: []Column{
			NumCol("SID", 5), NumCol("Serial", 6), Col("XID", 14), Col("State", 8), NumCol("Open", 7), NumCol("Idle", 7), NumCol("Undo", 7),
			NumCol("Records", 8), NumCol("Blkng", 5), Col("User", 14), Col("PDB", 10), Col("Machine", 14), Col("Program", 16), Col("SQL_ID", 13),
			Col("SQL", 0),
		},
		DefaultSort: Desc(4),
	}
	idle := 0
	for i := range st.txns {
		x := &st.txns[i]
		idleSecs := N(x.IdleSecs, "")
		if x.State == "IDLE" {
			idle++
			idleSecs = NF(x.IdleSecs, FmtSecs)
		}
		tone := WarnIf(x.OpenSecs >= 5)
		if x.OpenSecs >= 30 || x.Blocking > 0 {
			tone = Bad
		}
		row := Row{
			Cells: []Cell{
				idCell(x.SID), idCell(x.Serial), S(x.XID), S(x.State), NF(x.OpenSecs, FmtSecs), idleSecs, NF(x.UndoBytes, FmtBytes),
				NF(x.UndoRecords, FmtNum), countCell(x.Blocking), S(x.User), S(x.PDB), S(x.Machine), S(x.Program), S(x.SQLID), S(x.Text),
			},
			Tone: tone, Detail: x.Raw, Title: fmt.Sprintf("transaction %s (session %d,%d)", x.XID, x.SID, x.Serial),
		}
		if !x.Background {
			row.Kill = &KillTarget{ID: x.SID, What: "transaction", Data: killData{serial: x.Serial}}
		}
		t.Rows = append(t.Rows, row)
	}
	t.Title = fmt.Sprintf("%d open transactions, %d idle in transaction (k = kill session, rolls back)", len(t.Rows), idle)
	return t
}

// --- L: 블로킹 체인 ---

func locksTable(st *server) *Table {
	t := &Table{Columns: []Column{
		Col("SID", 12), NumCol("Serial", 6), NumCol("BlkBy", 6), NumCol("Blocking", 8), NumCol("Waited", 8), Col("Status", 8), Col("Wait", 30),
		Col("Mode", 4), Col("Object", 24), Col("User", 14), Col("PDB", 10), Col("Machine", 14), Col("Program", 16), Col("SQL", 0),
	}}
	insts := map[int64]bool{}
	for i := range st.sessions {
		insts[st.sessions[i].Inst] = true
	}
	heads := 0
	for _, b := range blockingChains(st.sessions) {
		o := &st.sessions[b.Index]
		tone := WarnIf(OrZero(o.WaitMs) >= 5000)
		sid := strconv.FormatInt(o.SID, 10) + When(len(insts) > 1, "@%d", o.Inst)
		if b.Depth == 0 {
			tone = Bad // 체인의 머리: 원인
			if b.Blocking > 0 {
				heads++
			}
		} else {
			sid = strings.Repeat("  ", b.Depth) + "└ " + sid
		}
		waited := N(0, "")
		if o.isBlocked() {
			waited = Opt(o.WaitMs, FmtMs)
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				N(float64(o.SID), sid), idCell(o.Serial), N(float64(o.BlockedBy), o.Blocker), countCell(float64(b.Blocking)), waited, S(o.Status),
				S(o.Wait), S(o.LockMode), S(o.Object), S(o.User), S(o.PDB), S(o.Machine), S(o.Program), S(o.Text),
			},
			Tone: tone, Detail: o.Raw, Title: o.title(), Kill: o.killTarget(),
		})
	}
	t.Title = fmt.Sprintf("%d sessions in %d blocking chains (head blocker first)", len(t.Rows), heads)
	if r := st.rates(); r != nil {
		t.Title += fmt.Sprintf(" │ enqueue waits/s %s │ deadlocks/s %s", FmtRate(r.per("enqueue waits")), FmtRate(r.per("enqueue deadlocks")))
	}
	return t
}

// --- W: 대기 이벤트 ---

func waitsTable(st *server, showAll bool) *Table {
	t := &Table{
		Title: "wait events (v$system_event)",
		Columns: []Column{
			Col("Event", 40), Col("Class", 14), NumCol("ms/s", 9), NumCol("Now%", 6), NumCol("Waits/s", 8), NumCol("AvgWait", 9), NumCol("bg ms/s", 9),
			NumCol("Total", 8), NumCol("Total%", 7), NumCol("Waits", 9),
		},
		DefaultSort: Desc(2),
	}
	if st.status == nil {
		return t
	}
	dt := 0.0 // 0이면 아직 비교할 표본이 없다
	r := st.rates()
	if r != nil {
		dt = r.dt
	}
	type entry struct {
		name          string
		total, change waitStat // change: 이전 표본 이후
	}
	var entries []entry
	var sumTotal, sumNow float64
	add := func(e entry) {
		if e.total.class != "Idle" {
			sumTotal += e.total.fgUs
			sumNow += e.change.fgUs
		}
		entries = append(entries, e)
	}
	// DB CPU는 대기가 아니지만 사용자 세션의 시간이 어디로 갔는지 보려면 함께 있어야 한다.
	cpu := entry{name: "DB CPU", total: waitStat{class: "CPU", fgUs: st.status.Num("time", "DB CPU")}}
	if r != nil {
		cpu.change.fgUs = r.delta("time", "DB CPU")
	}
	add(cpu)
	for _, name := range st.status.Doc("waits").Keys() {
		e := entry{name: name, total: waitOf(st.status, name)}
		if !showAll && e.total.class == "Idle" {
			continue
		}
		if r != nil && st.prev.Get("waits", name) != nil { // 처음 보는 이벤트는 기준값이 없으므로 0
			p := waitOf(st.prev, name)
			e.change = waitStat{"", max(0, e.total.waits-p.waits), max(0, e.total.us-p.us), max(0, e.total.fgUs-p.fgUs)}
		}
		add(e)
	}
	slices.SortStableFunc(entries, func(a, b entry) int {
		return cmp.Or(cmp.Compare(b.total.fgUs, a.total.fgUs), cmp.Compare(a.name, b.name))
	})
	for i := range entries {
		e := &entries[i]
		idle := e.total.class == "Idle"
		share := func(v, sum float64) Cell { // Idle은 합계에 들어가지 않는다
			if idle {
				return N(0, "")
			}
			return NF(Pct(v, sum), FmtPct)
		}
		us, n := e.change.us, e.change.waits
		if n == 0 {
			us, n = e.total.us, e.total.waits
		}
		avg := N(0, "")
		if n > 0 {
			avg = NF(us/n/1000, FmtMs)
		}
		rate := ratio(e.change.fgUs/1000, dt)
		tone := WarnIf(slices.Contains([]string{"Application", "Concurrency", "Configuration"}, e.total.class))
		if rate == 0 || idle {
			tone = Dim
		}
		t.Rows = append(t.Rows, Row{Tone: tone, Cells: []Cell{
			S(e.name), S(e.total.class), NF(rate, FmtRate), share(e.change.fgUs, sumNow), NF(ratio(e.change.waits, dt), FmtRate), avg,
			NF(ratio(max(0, e.change.us-e.change.fgUs)/1000, dt), FmtRate), N(e.total.fgUs, FmtSecs(e.total.fgUs/1e6)),
			share(e.total.fgUs, sumTotal), NF(e.total.waits, FmtNum),
		}})
	}
	t.Title = fmt.Sprintf("%s ms/s of CPU and waits in user sessions; bg = background processes%s", FmtRate(ratio(sumNow/1000, dt)),
		When(!showAll, " (idle waits hidden; i = show all)"))
	return t
}

// --- S: 시간별 상태 ---

// statusRow는 S 모드의 한 줄이다. 이력이 길어도 원본 표본을 붙잡지 않게 미리 만들어 둔다.
func statusRow(at time.Time, r *rates, g gauges) Row {
	per := func(k string) Cell { return NF(r.per(k), FmtRate) }
	size := func(k string) Cell { return NF(r.per(k), FmtBytes) }
	return Row{Tone: WarnIf(g.blocked > 0 || r.per("enqueue deadlocks") > 0), Cells: []Cell{
		S(at.Format("15:04:05")), per("execute count"), per("user commits"), per("user rollbacks"), per("parse count (hard)"), per("logons cumulative"),
		NF(g.sessions, FmtNum), NF(g.active, FmtNum), NF(g.blocked, Disp), NF(r.avgSessions("DB time"), fmt2), NF(r.avgSessions("DB CPU"), fmt2),
		Opt(r.hostCPU(), fmt0), per("session logical reads"), Opt(r.hitRatio(), Fmt1), size("physical read total bytes"),
		size("physical write total bytes"), Opt(r.avgWait(readEvents...), fmt2), size("redo size"), Opt(r.avgWait("log file sync"), fmt2), NF(r.waitMs, FmtRate),
	}}
}

func statusTable(st *server) *Table {
	return &Table{
		Title: "one row per refresh, newest first; rates are per second, aas = average active sessions, latency in ms",
		Columns: []Column{
			Col("Time", 8), NumCol("exec", 7), NumCol("commit", 7), NumCol("rollb", 6), NumCol("hardp", 6), NumCol("logon", 6), NumCol("sess", 5),
			NumCol("act", 4), NumCol("blk", 4), NumCol("aas", 6), NumCol("aasCPU", 6), NumCol("cpu", 4), NumCol("gets", 7), NumCol("hit%", 5),
			NumCol("ioR/s", 7), NumCol("ioW/s", 7), NumCol("rLat", 6), NumCol("redo/s", 7), NumCol("sync", 6), NumCol("waitms", 7),
		},
		Rows: slices.Clone(st.history), Fixed: true,
	}
}

// --- B: 메모리, redo, undo ---

func buffersTable(st *server) *Table {
	t := &Table{
		Title:   "SGA, PGA, redo and undo",
		Columns: []Column{Col("Metric", 40), NumCol("Value", 34), NumCol("Rate", 14)},
		Fixed:   true,
	}
	if st.status == nil {
		return t
	}
	s, r := st.status, st.rates()
	row := func(tone Tone, name, value, rate string) {
		t.Rows = append(t.Rows, Row{Cells: []Cell{S(name), S(value), S(rate)}, Tone: tone})
	}
	gauge := func(tone Tone, name, value string) { row(tone, name, value, "") }
	rate := func(name, stat string, f func(float64) string) {
		text := ""
		if r != nil {
			text = f(r.per(stat)) + "/s"
		}
		row(Normal, name, "", text)
	}
	size := func(group, key string) string { return FmtBytes(s.Num(group, key)) }

	for _, k := range []string{"Maximum SGA Size", "Buffer Cache Size", "Shared Pool Size", "Large Pool Size", "Java Pool Size", "Streams Pool Size",
		"In-Memory Area Size", "Redo Buffers", "Free SGA Memory Available"} {
		if s.Get("sga", k) != nil {
			gauge(Normal, "SGA: "+k, size("sga", k))
		}
	}
	target, alloc := s.Num("pga", "aggregate PGA target parameter"), s.Num("pga", "total PGA allocated")
	gauge(WarnIf(target > 0 && alloc > target), "PGA allocated", FmtBytes(alloc)+When(target > 0, " (%s of target %s)", FmtPct(Pct(alloc, target)), FmtBytes(target)))
	gauge(Normal, "PGA in use", size("pga", "total PGA inuse"))
	gauge(Normal, "PGA maximum allocated", size("pga", "maximum PGA allocated"))
	over := s.Num("pga", "over allocation count")
	gauge(WarnIf(over > 0), "PGA over allocation count", FmtNum(over))
	gauge(Normal, "PGA cache hit", FmtPct(s.Num("pga", "cache hit percentage")))
	if r != nil {
		gauge(Normal, "buffer cache hit ratio", OptText(r.hitRatio(), FmtPct, "-"))
		hard := Pct(r.delta("stat", "parse count (hard)"), r.delta("stat", "parse count (total)"))
		gauge(WarnIf(hard >= 30 && r.per("parse count (hard)") >= 20), "hard parse ratio", FmtPct(hard))
	}
	rate("logical reads", "session logical reads", FmtRate)
	rate("block changes", "db block changes", FmtRate)
	rate("physical reads (cache)", "physical reads cache", FmtRate)
	rate("physical reads (direct)", "physical reads direct", FmtRate)
	rate("physical writes", "physical writes", FmtRate)
	rate("checkpoint writes", "DBWR checkpoint buffers written", FmtRate)
	rate("free buffer requests", "free buffer requested", FmtRate)
	rate("sorts on disk", "sorts (disk)", FmtRate)
	rate("one-pass work areas", "workarea executions - onepass", FmtRate)
	rate("multi-pass work areas", "workarea executions - multipass", FmtRate)
	rate("redo generated", "redo size", FmtBytes)
	rate("redo writes", "redo writes", FmtRate)
	rate("redo log space requests", "redo log space requests", FmtRate)
	if r != nil {
		for _, e := range []string{"log file sync", "log file parallel write"} {
			if v := r.avgWait(e); v != nil {
				row(Normal, e, "", FmtMs(*v)+" avg")
			}
		}
	}
	rate("undo generated", "undo change vector size", FmtBytes)
	if st.memory == nil {
		return t
	}
	u := st.memory.undo
	gauge(Normal, "undo tuned retention", FmtSecs(u.Num("tuned_retention")))
	gauge(Normal, "longest query (24h)", FmtSecs(u.Num("max_query_secs")))
	tooOld, noSpace := u.Num("too_old_errors"), u.Num("no_space_errors")
	gauge(WarnIf(tooOld+noSpace > 0), "ORA-01555 / out of undo space (24h)", FmtNum(tooOld)+" / "+FmtNum(noSpace))
	threads := map[float64]bool{}
	for _, l := range st.memory.redo {
		th := l.Num("thread")
		if !threads[th] {
			threads[th] = true
			n := l.Num("switches_hour")
			gauge(WarnIf(n > 12), fmt.Sprintf("log switches, thread %s (1h / 24h)", Disp(th)), FmtNum(n)+" / "+FmtNum(l.Num("switches_day")))
		}
		tone := Dim
		if l.Str("status") == "CURRENT" {
			tone = Good
		}
		gauge(tone, fmt.Sprintf("redo log %s.%s %s", Disp(th), Disp(l.Num("grp")), strings.ToLower(l.Str("status"))),
			fmt.Sprintf("%s seq %s%s", FmtBytes(l.Num("bytes")), Disp(l.Num("seq")), When(l.Get("age") != nil, " since %s", FmtSecs(l.Num("age")))))
	}
	for _, c := range st.memory.sgastat {
		gauge(Dim, c.Str("pool")+": "+c.Str("name"), FmtBytes(c.Num("bytes")))
	}
	return t
}

// --- R: Data Guard ---

func replTable(st *server) *Table {
	t := &Table{Title: "Data Guard", Columns: []Column{
		Col("Type", 20), Col("Name", 24), Col("Status", 16), Col("Mode", 28), NumCol("Seq", 8), NumCol("Applied", 8), NumCol("Transport", 9),
		NumCol("Apply lag", 9), Col("Note", 0),
	}}
	if st.repl == nil {
		return t
	}
	if st.repl.Err != "" {
		t.Title = "not available: " + st.repl.Err
		return t
	}
	for i := range st.repl.Rows {
		m := &st.repl.Rows[i]
		tone := WarnIf(OrZero(m.ApplyLag) >= 10 || OrZero(m.TransportLag) >= 10)
		if m.Bad {
			tone = Bad
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(m.Kind), S(m.Name), S(m.Status), S(m.Mode), Opt(m.Seq, Disp), Opt(m.Applied, Disp), Opt(m.TransportLag, FmtSecs),
				Opt(m.ApplyLag, FmtSecs), S(m.Note),
			},
			Tone: tone, Detail: m.Raw, Title: strings.TrimSpace(m.Kind + " " + m.Name),
		})
	}
	g, low := newGauges(st.status), func(k string) string { return strings.ToLower(st.status.Str(k)) }
	t.Title = fmt.Sprintf("Data Guard │ %s is %s │ %s │ switchover %s", g.name, low("database_role"), low("protection_mode"), low("switchover_status"))
	return t
}

// --- I: 파일 I/O ---

func filesTable(st *server, showAll bool) *Table {
	t := &Table{
		Title: "collecting baseline… (rates appear after the second sample)",
		Columns: []Column{
			Col("Type", 6), Col("PDB", 10), Col("Tablespace", 14), NumCol("Total/s", 8), NumCol("Reads/s", 8), NumCol("Read/s", 8), NumCol("rLat", 8),
			NumCol("Writes/s", 8), NumCol("Write/s", 8), NumCol("wLat", 8), NumCol("avgRLat", 8), NumCol("avgWLat", 8), NumCol("Size", 8), Col("File", 0),
		},
		DefaultSort: Desc(3),
	}
	for _, x := range st.files.Rows {
		if !showAll && st.files.Ready && x.R["reads"]+x.R["writes"] == 0 {
			continue
		}
		f := x.Row
		rlat, wlat := ioLatency(x.R, "read"), ioLatency(x.R, "write")
		tone := WarnIf(max(rlat, wlat) >= 20)
		if max(rlat, wlat) >= 100 {
			tone = Bad
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(f.Kind), S(f.PDB), S(f.Tablespace), NF(fileBytes(x), FmtBytes), NF(x.R["reads"], FmtRate), NF(x.R["read_bytes"], FmtBytes),
				NF(rlat, FmtMs), NF(x.R["writes"], FmtRate), NF(x.R["write_bytes"], FmtBytes), NF(wlat, FmtMs),
				NF(ioLatency(f.c, "read"), FmtMs), NF(ioLatency(f.c, "write"), FmtMs), // 누적 평균 (인스턴스 시작 이후)
				N(f.Size, When(f.Size > 0, "%s", FmtBytes(f.Size))), S(f.Path),
			},
			Tone: tone, Detail: f.Raw, Title: f.Path,
		})
	}
	if st.files.Ready {
		t.Title = "per-file I/O; latency = time per read/write in this interval" + When(!showAll, " (idle files hidden; i = show all)")
	}
	return t
}

// --- P: 상위 SQL ---

func topSQLTable(st *server, showAll bool) *Table {
	t := &Table{
		Title: "top 200 SQL by total elapsed time (rates appear after the second sample, ≥5s)",
		Columns: []Column{
			Col("SQL_ID", 13), NumCol("Execs/s", 8), NumCol("ms/s", 8), NumCol("CPUms/s", 8), NumCol("AvgTime", 8), NumCol("AvgGets", 8),
			NumCol("AvgDisk", 8), NumCol("AvgRows", 8), NumCol("Execs", 8), NumCol("Elapsed", 8), NumCol("LastRun", 8), Col("PDB", 10), Col("SQL", 0),
		},
		DefaultSort: Desc(9),
	}
	for _, x := range st.queries.Rows {
		if !showAll && st.queries.Ready && x.R["executions"] == 0 && x.R["elapsed_time"] == 0 {
			continue
		}
		q, c, ms := x.Row, x.Row.c, x.R["elapsed_time"]/1000
		// 첫 실행이 끝나지 않은 SQL은 실행 횟수가 0일 수 있다.
		avg := func(k string) float64 { return c[k] / max(1, c["executions"]) }
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(q.SQLID), NF(x.R["executions"], FmtRate), NF(ms, FmtRate), NF(x.R["cpu_time"]/1000, FmtRate), NF(avg("elapsed_time")/1000, FmtMs),
				NF(avg("buffer_gets"), FmtNum), NF(avg("disk_reads"), FmtNum), NF(avg("rows_processed"), FmtNum), NF(c["executions"], FmtNum),
				N(c["elapsed_time"], FmtSecs(c["elapsed_time"]/1e6)),
				N(-q.Ago, FmtSecs(q.Ago)), // 최근에 실행된 것이 위로 오게 음수로 정렬한다
				S(q.PDB), S(q.Text),
			},
			Tone: WarnIf(ms >= 500), Detail: q.Raw, Title: fmt.Sprintf("SQL_ID %s plan %d", q.SQLID, q.Plan), // 1000ms/s = 활성 세션 1개
		})
	}
	if st.queries.Ready {
		t.Title = "top 200 SQL by total elapsed time; rates over the last interval (min 5s)" + When(!showAll, " (idle hidden; i = show all)")
		t.DefaultSort = Desc(2)
	}
	return t
}

// --- D: 테이블스페이스 ---

func spacesTable(st *server) *Table {
	t := &Table{
		Columns: []Column{
			Col("PDB", 12), Col("Tablespace", 24), Col("Type", 10), Col("Status", 10), NumCol("Size", 9), NumCol("Used", 9), NumCol("Max", 9),
			NumCol("Used%", 7), NumCol("Files", 5), Col("AutoExt", 7), Col("", 0),
		},
		DefaultSort: Desc(7),
	}
	total, count := 0.0, 0
	for i := range st.spaces {
		s := &st.spaces[i]
		if s.Kind != "RECOVERY" {
			total += s.Size
			count++
		}
		tone, pct := Normal, OrZero(s.UsedPct)
		switch {
		case pct >= 95 || s.Status == "OFFLINE":
			tone = Bad
		case pct >= 85:
			tone = Warn
		}
		used := Blank()
		if s.UsedPct != nil {
			used = NF(s.Used, FmtBytes)
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(s.PDB), S(s.Name), S(s.Kind), S(s.Status), NF(s.Size, FmtBytes), used, NF(s.Max, FmtBytes), Opt(s.UsedPct, FmtPct),
				NF(s.Files, Disp), S(When(s.AutoExtend, "yes")), S(strings.Repeat("█", int(max(0, min(pct, 100))/5))),
			},
			Tone: tone, Detail: s.Raw, Title: strings.TrimSpace(s.PDB + " " + s.Name),
		})
	}
	t.Title = fmt.Sprintf("%d tablespaces, %s allocated; Used%% = of the maximum size incl. autoextend", count, FmtBytes(total))
	return t
}
