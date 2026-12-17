package mongo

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

func fmt2(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

// detail은 상세 팝업(문서 전체)이다. JSON은 열 때만 만든다.
func detail(r Row, d *Doc) Row {
	if d == nil {
		return r
	}
	r.Title, r.More = "detail", func() string { return pretty(d) }
	for _, k := range []string{"opid", "name", "db"} {
		if v := str(d, k); v != "" {
			r.Title = k + ": " + v
			break
		}
	}
	return r
}

// header는 모든 모드 위에 표시되는 서버 정보, 처리량, 자원이다.
func header(s core.Server) []string {
	st := s.(*server)
	if st.status == nil {
		return []string{st.Name + ": waiting for first sample…"}
	}
	g, process := newGauges(st.status), "mongod"
	if g.mongos() {
		process = "mongos"
	}
	lines := []string{fmt.Sprintf("%s │ %s %s │ %s │ up %s │ conns %s (active %s, avail %s) │ mem %s",
		g.host, process, g.version, g.roleText(), FmtSecs(g.uptime), FmtNum(g.connCurrent), FmtNum(g.connActive), FmtNum(g.connAvailable),
		FmtBytes(g.residentMB*1024*1024))}
	r := st.rates()
	if r == nil {
		return append(lines, "collecting baseline for rates…")
	}
	op := func(name string) string { return FmtRate(r.op(name)) }
	docs := func(name string) string { return FmtRate(r.docs(name)) }
	per := func(path ...string) string { return FmtRate(r.per(path...)) }
	return append(lines,
		fmt.Sprintf("ops/s %s │ ins %s qry %s upd %s del %s gm %s cmd %s │ repl %s │ net in %s/s out %s/s │ new conns %s/s",
			FmtRate(r.totalOps()), op("insert"), op("query"), op("update"), op("delete"), op("getmore"), op("command"), FmtRate(r.replOps()),
			FmtBytes(r.per("network", "bytesIn")), FmtBytes(r.per("network", "bytesOut")), per("connections", "totalCreated")),
		fmt.Sprintf("latency r %sms w %sms c %sms │ queue r/w %s/%s active r/w %s/%s │ cache %s dirty %s │ txn open %s active %s inactive %s",
			fmt2(r.latencyMs("reads")), fmt2(r.latencyMs("writes")), fmt2(r.latencyMs("commands")), Disp(g.queueR), Disp(g.queueW),
			Disp(g.activeR), Disp(g.activeW), FmtPct(g.usedPct()), FmtPct(g.dirtyPct()), Disp(g.txnOpen), Disp(g.txnActive), Disp(g.txnInactive)),
		fmt.Sprintf("docs/s ret %s ins %s upd %s del %s │ scanned/s keys %s docs %s │ req/s %s │ txn/s commit %s abort %s │ asserts/s %s │ faults/s %s",
			docs("returned"), docs("inserted"), docs("updated"), docs("deleted"), per("metrics", "queryExecutor", "scanned"),
			per("metrics", "queryExecutor", "scannedObjects"), per("network", "numRequests"), per("transactions", "totalCommitted"),
			per("transactions", "totalAborted"), FmtRate(r.sum("asserts", "regular", "warning", "msg", "user", "rollovers")),
			per("extra_info", "page_faults")))
}

func build(mode byte, s core.Server, showAll bool) *Table {
	st := s.(*server)
	switch mode {
	case Queries:
		return queriesTable(st, showAll)
	case Transactions:
		return txnsTable(st)
	case Locks:
		return locksTable(st)
	case Commands:
		return commandsTable(st, showAll)
	case Status:
		return statusTable(st)
	case Buffers:
		return buffersTable(st)
	case Replication:
		return replTable(st)
	case Top:
		return topTable(st, showAll)
	}
	return databasesTable(st)
}

// --- A: 전체 서버 ---

func overviewHeader(servers []core.Server) []string {
	var up int
	var down []string
	var ops, conns float64
	var maxLag *float64
	for _, s := range servers {
		st := s.(*server)
		if l := st.repl.selfLag(); l != nil && (maxLag == nil || *l > *maxLag) {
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
		conns += st.status.Num("connections", "current")
		if r := st.rates(); r != nil {
			ops += r.totalOps()
		}
	}
	waiting := len(servers) - up - len(down)
	lines := []string{fmt.Sprintf("%d servers │ %d up │ %d down%s │ total ops/s %s │ conns %s │ max repl lag %s",
		len(servers), up, len(down), When(waiting > 0, " │ %d connecting", waiting), FmtRate(ops), FmtNum(conns), OptText(maxLag, FmtSecs, "n/a"))}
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
			Col("Server", 28), Col("Role", 14), Col("Version", 7), NumCol("Up", 7), NumCol("Conns", 6), NumCol("Ops/s", 7), NumCol("ins", 6),
			NumCol("qry", 6), NumCol("upd", 6), NumCol("del", 6), NumCol("netIn", 7), NumCol("netOut", 7), NumCol("qr|qw", 6), NumCol("rLat", 6),
			NumCol("wLat", 6), NumCol("Cache", 6), NumCol("Lag", 6), Col("Status", 0),
		},
	}
	for i, s := range servers {
		st := s.(*server)
		tone, text := Normal, "ok"
		if st.Err != "" {
			tone, text = Bad, "DOWN: "+strings.ReplaceAll(st.Err, "serverStatus failed: ", "")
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
		g, lag, r := newGauges(st.status), st.repl.selfLag(), st.rates()
		if st.Err == "" {
			tone = WarnIf(OrZero(lag) >= 10 || g.dirtyPct() > 20 || g.usedPct() > 95 || g.queued() > 0)
		}
		rate := func(f func(*rates) float64, format func(float64) string) Cell {
			if r == nil {
				return Blank()
			}
			return NF(f(r), format)
		}
		per := func(format func(float64) string, path ...string) Cell {
			return rate(func(r *rates) float64 { return r.per(path...) }, format)
		}
		latency := func(bucket string) Cell { return rate(func(r *rates) float64 { return r.latencyMs(bucket) }, fmt2) }
		t.Rows = append(t.Rows, detail(Row{
			Cells: []Cell{
				S(st.Name), S(g.roleText()), S(g.version), NF(g.uptime, FmtSecs), NF(g.connCurrent, FmtNum), rate((*rates).totalOps, FmtRate),
				per(FmtRate, "opcounters", "insert"), per(FmtRate, "opcounters", "query"), per(FmtRate, "opcounters", "update"),
				per(FmtRate, "opcounters", "delete"), per(FmtBytes, "network", "bytesIn"), per(FmtBytes, "network", "bytesOut"),
				N(g.queued(), g.queueText()), latency("reads"), latency("writes"), NF(g.usedPct(), FmtPct), Opt(lag, FmtSecs), S(text),
			},
			Tone: tone, Server: i,
		}, st.status))
	}
	return t
}

// --- Q, T, L: 작업 ---

func killOp(o *Op) *KillTarget {
	if o.ID == nil {
		return nil
	}
	return &KillTarget{What: "op", Data: o.ID}
}

func intCell(n int64) Cell { return N(float64(n), strconv.FormatInt(n, 10)) }

func queriesTable(st *server, showAll bool) *Table {
	t := &Table{
		Columns: []Column{
			Col("Opid", 10), NumCol("Time", 7), Col("Op", 9), Col("Namespace", 24), Col("Client", 21), Col("App", 14), Col("User", 12),
			Col("Plan", 12), NumCol("Yld", 5), Col("Command", 0),
		},
		DefaultSort: Desc(1),
	}
	hidden := 0
	for i := range st.ops {
		o := &st.ops[i]
		if !showAll && o.isBackground() {
			hidden++
			continue
		}
		tone := Normal
		switch {
		case o.WaitingFor != "":
			tone = Bad
		case o.Secs >= 10:
			tone = Warn
		case !o.Active:
			tone = Dim
		}
		t.Rows = append(t.Rows, detail(Row{
			Cells: []Cell{
				S(o.IDText), NF(o.Secs, FmtSecs), S(cmp.Or(o.Op, o.Kind)), S(o.NS), S(cmp.Or(o.Client, o.Desc)), S(o.App), S(o.User), S(o.Plan),
				intCell(o.Yields), S(cmp.Or(o.Command, o.Msg, o.Desc)),
			},
			Tone: tone, Kill: killOp(o),
		}, o.Raw))
	}
	t.Title = fmt.Sprintf("%d operations%s", len(t.Rows), When(hidden > 0, " (%d background/idle hidden; i = show)", hidden))
	return t
}

func txnsTable(st *server) *Table {
	t := &Table{
		Columns: []Column{
			Col("Opid", 10), Col("Session", 12), NumCol("TxnNum", 7), Col("State", 8), NumCol("Open", 7), NumCol("Active", 7), NumCol("Idle", 7),
			Col("RC", 9), Col("Client", 21), Col("App", 14), Col("Namespace", 22), Col("Command", 0),
		},
		DefaultSort: Desc(4),
	}
	for i := range st.ops {
		o := &st.ops[i]
		x := o.Txn
		if x == nil {
			continue
		}
		tone, state, kill := WarnIf(x.OpenSecs >= 5), "INACTIVE", killOp(o)
		if x.OpenSecs >= 30 {
			tone = Bad
		}
		if o.Active {
			state = "ACTIVE"
		}
		if o.LSID != nil { // 세션을 kill하면 idle 상태여도 트랜잭션이 중단된다
			kill = &KillTarget{What: "session", Data: o.LSID}
		}
		t.Rows = append(t.Rows, detail(Row{
			Cells: []Cell{
				S(o.IDText), S(o.LSIDText), intCell(x.Number), S(state), NF(x.OpenSecs, FmtSecs), NF(x.ActiveSecs, FmtSecs), NF(x.InactiveSecs, FmtSecs),
				S(x.ReadConcern), S(o.Client), S(o.App), S(o.NS), S(o.Command),
			},
			Tone: tone, Kill: kill,
		}, o.Raw))
	}
	t.Title = fmt.Sprintf("%d open transactions (k = kill session)", len(t.Rows))
	return t
}

func locksTable(st *server) *Table {
	t := &Table{
		Columns: []Column{
			Col("Opid", 10), NumCol("Time", 7), Col("Op", 9), Col("Namespace", 24), Col("Waiting", 16), Col("Locks", 36), Col("Client", 21),
			Col("Command", 0),
		},
		DefaultSort: Desc(1),
	}
	for i := range st.ops {
		o := &st.ops[i]
		if o.WaitingFor == "" {
			continue
		}
		tone := Warn
		if o.Secs >= 5 {
			tone = Bad
		}
		t.Rows = append(t.Rows, detail(Row{
			Cells: []Cell{S(o.IDText), NF(o.Secs, FmtSecs), S(o.Op), S(o.NS), S(o.WaitingFor), S(o.Locks), S(o.Client), S(o.Command)},
			Tone:  tone, Kill: killOp(o),
		}, o.Raw))
	}
	t.Title = fmt.Sprintf("%d operations waiting for locks / latches / flow control", len(t.Rows))
	return t
}

// --- C: 커맨드 요약 ---

func commandsTable(st *server, showAll bool) *Table {
	t := &Table{
		Title: "command counters (metrics.commands)",
		Columns: []Column{
			Col("Command", 32), NumCol("Rate/s", 9), NumCol("Rate%", 7), NumCol("Total", 10), NumCol("Total%", 7), NumCol("Failed", 9),
			NumCol("Fail/s", 8),
		},
		DefaultSort: Desc(1),
	}
	if st.status == nil {
		return t
	}
	type entry struct {
		name                          string
		total, failed, rate, failRate float64
	}
	var entries []entry
	var sumRate, sumTotal float64
	r, commands := st.rates(), subDoc(st.status, "metrics", "commands")
	for _, name := range commands.Keys() {
		c := subDoc(commands, name)
		if c.Get("total") == nil {
			continue
		}
		e := entry{name: name, total: c.Num("total"), failed: c.Num("failed")}
		if r != nil && r.prev.Get("metrics", "commands", name, "total") != nil {
			e.rate, e.failRate = r.per("metrics", "commands", name, "total"), r.per("metrics", "commands", name, "failed")
		}
		sumRate += e.rate
		sumTotal += e.total
		entries = append(entries, e)
	}
	// 이후의 안정 정렬이 동률(예: 0/s인 행이 많을 때)에서 이 순서를 유지한다.
	slices.SortFunc(entries, func(a, b entry) int { return cmp.Or(cmp.Compare(b.total, a.total), cmp.Compare(a.name, b.name)) })
	for _, e := range entries {
		if !showAll && e.total == 0 {
			continue
		}
		tone := Normal
		if e.failRate > 0 {
			tone = Bad
		} else if e.rate == 0 {
			tone = Dim
		}
		t.Rows = append(t.Rows, Row{Tone: tone, Cells: []Cell{
			S(e.name), NF(e.rate, FmtRate), NF(Pct(e.rate, sumRate), FmtPct), NF(e.total, FmtNum), NF(Pct(e.total, sumTotal), FmtPct),
			NF(e.failed, FmtNum), NF(e.failRate, FmtRate),
		}})
	}
	t.Title = fmt.Sprintf("%s commands/s across %d command types%s", FmtRate(sumRate), len(entries), When(!showAll, " (zero-total hidden; i = show all)"))
	return t
}

// --- S: 시간별 상태 ---

// statusRow는 S 모드의 한 줄이다. 이력이 길어도 원본 표본을 붙잡지 않게 미리 만들어 둔다.
func statusRow(at time.Time, r *rates, g gauges) Row {
	op := func(name string) Cell { return NF(r.op(name), FmtRate) }
	return Row{Tone: WarnIf(g.queued() > 0), Cells: []Cell{
		S(at.Format("15:04:05")), op("insert"), op("query"), op("update"), op("delete"), op("getmore"), op("command"), NF(r.replOps(), FmtRate),
		NF(g.connCurrent, FmtNum), NF(r.per("network", "bytesIn"), FmtBytes), NF(r.per("network", "bytesOut"), FmtBytes), S(g.queueText()),
		S(g.activeText()), NF(r.latencyMs("reads"), fmt2), NF(r.latencyMs("writes"), fmt2), NF(g.usedPct(), FmtPct), NF(g.dirtyPct(), FmtPct),
		NF(r.per("metrics", "queryExecutor", "scannedObjects"), FmtRate),
	}}
}

func statusTable(st *server) *Table {
	return &Table{
		Title: "one row per refresh, newest first; rates are per second",
		Columns: []Column{
			Col("Time", 8), NumCol("ins", 7), NumCol("qry", 7), NumCol("upd", 7), NumCol("del", 7), NumCol("gm", 6), NumCol("cmd", 7),
			NumCol("repl", 7), NumCol("conn", 6), NumCol("netIn", 7), NumCol("netOut", 7), NumCol("qr|qw", 7), NumCol("ar|aw", 7), NumCol("rLat", 6),
			NumCol("wLat", 6), NumCol("used", 6), NumCol("dirty", 6), NumCol("scanObj", 8),
		},
		Rows: slices.Clone(st.history), Fixed: true,
	}
}

// --- B: WiredTiger 캐시 ---

var wtCounters = []struct {
	label, key string
	bytes      bool
}{
	{"bytes read into cache", "bytes read into cache", true},
	{"bytes written from cache", "bytes written from cache", true},
	{"pages read into cache", "pages read into cache", false},
	{"pages written from cache", "pages written from cache", false},
	{"pages requested from cache", "pages requested from the cache", false},
	{"unmodified pages evicted", "unmodified pages evicted", false},
	{"modified pages evicted", "modified pages evicted", false},
	{"app threads evicting pages", "pages evicted by application threads", false},
	{"eviction worker pages", "eviction worker thread evicting pages", false},
}

func buffersTable(st *server) *Table {
	t := &Table{
		Title:   "WiredTiger cache, eviction and concurrency tickets",
		Columns: []Column{Col("Metric", 30), NumCol("Value", 24), NumCol("Rate", 14)},
		Fixed:   true,
	}
	if st.status == nil {
		return t
	}
	g, r := newGauges(st.status), st.rates()
	row := func(tone Tone, name, value, rate string) {
		t.Rows = append(t.Rows, Row{Cells: []Cell{S(name), S(value), S(rate)}, Tone: tone})
	}
	grade := func(v, warn, bad float64) Tone {
		if v > bad {
			return Bad
		}
		return WarnIf(v > warn)
	}
	used, dirty := g.usedPct(), g.dirtyPct()
	row(Normal, "storage engine", g.engine, "")
	row(Normal, "cache size (max)", FmtBytes(g.cacheMax), "")
	row(grade(used, 80, 95), "cache used", fmt.Sprintf("%s (%s)", FmtBytes(g.cacheUsed), FmtPct(used)), "")
	row(grade(dirty, 5, 20), "cache dirty", fmt.Sprintf("%s (%s)", FmtBytes(g.cacheDirty), FmtPct(dirty)), "")
	row(Normal, "pages in cache", FmtNum(st.status.Num("wiredTiger", "cache", "pages currently held in the cache")), "")
	tickets := func(name string, out, total float64) {
		tone := Normal
		if total > 0 && out >= total {
			tone = Bad
		}
		row(tone, name, fmt.Sprintf("%s / %s in use", Disp(out), Disp(total)), "")
	}
	tickets("read tickets", g.ticketsROut, g.ticketsRTotal)
	tickets("write tickets", g.ticketsWOut, g.ticketsWTotal)
	running := "no"
	if st.status.Num("wiredTiger", "transaction", "transaction checkpoint currently running") > 0 {
		running = "yes"
	}
	row(Normal, "checkpoint running", running, "")
	row(Normal, "last checkpoint time", Disp(st.status.Num("wiredTiger", "transaction", "transaction checkpoint most recent time (msecs)"))+" ms", "")
	for _, c := range wtCounters {
		v, format, rateFormat := 0.0, FmtNum, FmtRate
		if c.bytes {
			format, rateFormat = FmtBytes, FmtBytes
		}
		if r != nil {
			v = r.per("wiredTiger", "cache", c.key)
		}
		// 애플리케이션 스레드가 eviction을 함 = 캐시 압박
		row(WarnIf(strings.Contains(c.key, "application threads") && v > 0), c.label, format(st.status.Num("wiredTiger", "cache", c.key)), rateFormat(v)+"/s")
	}
	return t
}

// --- R: 복제 ---

func replTable(st *server) *Table {
	t := &Table{
		Title: "replica set",
		Columns: []Column{
			Col("Member (* = this)", 26), Col("State", 11), Col("Health", 6), NumCol("Uptime", 8), Col("Optime", 15), NumCol("Lag", 7),
			NumCol("Ping", 6), Col("Sync source", 22), Col("Message", 0),
		},
	}
	r := st.repl
	if r == nil {
		return t
	}
	if r.Err != "" {
		t.Title = "not available: " + r.Err
		return t
	}
	t.Title = fmt.Sprintf("replica set %s │ %d members │ oplog window %s", r.Set, len(r.Members), OptText(r.OplogWindow, FmtSecs, "n/a"))
	for _, m := range r.Members {
		tone, health, optime := Normal, "up", ""
		switch {
		case m.Health < 1:
			tone, health = Bad, "DOWN"
		case OrZero(m.Lag) >= 10:
			tone = Warn
		case m.StateNum == 1:
			tone = Good
		}
		if !m.Optime.IsZero() {
			optime = m.Optime.Local().Format("01-02 15:04:05")
		}
		t.Rows = append(t.Rows, detail(Row{Tone: tone, Cells: []Cell{
			S(m.Name + When(m.Self, " *")), S(m.State), N(m.Health, health), NF(m.Uptime, FmtSecs), S(optime), Opt(m.Lag, FmtSecs),
			Opt(m.PingMs, func(v float64) string { return Disp(v) + "ms" }), S(m.SyncSource), S(m.Message),
		}}, m.Raw))
	}
	return t
}

// --- O: 컬렉션별 활동 ---

func topTable(st *server, showAll bool) *Table {
	t := &Table{
		Title: "collecting baseline… (rates appear after the second sample)",
		Columns: []Column{
			Col("Namespace", 0), NumCol("Time%", 7), NumCol("R-Time%", 8), NumCol("W-Time%", 8), NumCol("Ops/s", 8), NumCol("Reads/s", 8),
			NumCol("Writes/s", 9), NumCol("Query/s", 8), NumCol("GetM/s", 7), NumCol("Ins/s", 7), NumCol("Upd/s", 7), NumCol("Del/s", 7),
			NumCol("Cmd/s", 7),
		},
		DefaultSort: Desc(1),
	}
	if st.topReady {
		t.Title = "per-collection activity; Time% = % of wall-clock spent" + When(!showAll, " (idle hidden; i = show all)")
	}
	for _, x := range st.top {
		if !showAll && x.v[topTimes] == 0 { // 작업 수
			continue
		}
		cells := []Cell{S(x.ns)}
		for i, v := range x.v {
			if i < topTimes {
				cells = append(cells, NF(v, FmtPct))
			} else {
				cells = append(cells, NF(v, FmtRate))
			}
		}
		t.Rows = append(t.Rows, Row{Cells: cells, Tone: WarnIf(x.v[0] >= 50)})
	}
	return t
}

// --- D: 데이터베이스 ---

func databasesTable(st *server) *Table {
	t := &Table{
		Columns: []Column{
			Col("Database", 0), NumCol("Colls", 6), NumCol("Views", 6), NumCol("Objects", 9), NumCol("AvgObj", 8), NumCol("Data", 9),
			NumCol("Storage", 9), NumCol("Idx", 5), NumCol("IdxSize", 9), NumCol("Disk%", 7),
		},
		DefaultSort: Desc(6),
	}
	total := 0.0
	for i := range st.dbs {
		total += st.dbs[i].onDisk()
	}
	for i := range st.dbs {
		s := &st.dbs[i]
		num := func(k string) Cell { return NF(s.D.Num(k), FmtNum) }
		bytes := func(k string) Cell { return NF(s.D.Num(k), FmtBytes) }
		t.Rows = append(t.Rows, detail(Row{Cells: []Cell{
			S(s.Name), num("collections"), num("views"), num("objects"), bytes("avgObjSize"), bytes("dataSize"), bytes("storageSize"), num("indexes"),
			bytes("indexSize"), N(s.onDisk(), FmtPct(Pct(s.onDisk(), total))),
		}}, s.D))
	}
	t.Title = fmt.Sprintf("%d databases, %s on disk (data + indexes)", len(st.dbs), FmtBytes(total))
	return t
}
