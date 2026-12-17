package pg

import (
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

func shortState(s string) string {
	return strings.NewReplacer("idle in transaction (aborted)", "idle in tx(ab)",
		"idle in transaction", "idle in tx", "fastpath function call", "fastpath").Replace(s)
}

var backendNames = map[string]string{
	"client backend": "client", "autovacuum worker": "autovacuum", "autovacuum launcher": "av launcher",
	"background writer": "bgwriter", "logical replication launcher": "logical rep",
	"logical replication worker": "logical rep", "parallel worker": "parallel",
}

func shortBackend(bt string) string {
	if s, ok := backendNames[bt]; ok {
		return s
	}
	return bt
}

// appName은 앱 이름이 없는 백그라운드 프로세스를 프로세스 종류로 보여 준다.
func appName(app, backendType string) string {
	if app == "" && !isClient(backendType) {
		return shortBackend(backendType)
	}
	return app
}

func fmtCount(v float64) string {
	if v >= 1e4 {
		return FmtNum(v)
	}
	return Disp(v)
}

func percent0(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) + "%" }

func lagText(g *gauges) string {
	if g.standby {
		rec := " no wal receiver"
		if g.receiver != "" {
			rec = " receiver " + g.receiver
		}
		return "standby replay delay " + OptText(g.replayDelay, FmtSecs, "n/a") + rec
	}
	if g.replicas == 0 {
		return "replicas 0"
	}
	behind := OrZero(g.replicaBytes)
	return fmt.Sprintf("replicas %s max lag %s%s", Disp(g.replicas), OptText(g.replicaLag, FmtSecs, "n/a"),
		When(behind != 0, " (%s behind)", FmtBytes(behind)))
}

// header는 모든 모드 위에 표시되는 서버 정보, 처리량, 자원이다.
func header(s core.Server) []string {
	st := s.(*server)
	if st.status == nil {
		return []string{st.Name + ": waiting for first sample…"}
	}
	g := newGauges(st.status)
	host := g.host
	if host == "" {
		host = st.Name
	}
	lines := []string{fmt.Sprintf("%s │ PostgreSQL %s │ %s │ up %s │ conns %s/%s (%s) client %s active %s idle-in-tx %s │ "+
		"shared_buffers %s hit %s", host, g.version, g.role(), FmtSecs(g.uptime), Disp(g.total), Disp(g.maxConns),
		FmtPct(g.connPct()), Disp(g.conns), Disp(g.active), Disp(g.idleInTxn), FmtBytes(g.sharedBuffers), FmtPct(g.hitRatio))}
	if r := st.rates(); r == nil {
		lines = append(lines, "collecting baseline for rates…")
	} else {
		db := func(k string) string { return FmtRate(r.per("db", k)) }
		bgw := func(k string) string { return FmtRate(r.per("bgw", k)) }
		hit := ""
		if h := r.hitRatio(); h != nil {
			hit = " (" + FmtPct(*h) + ")"
		}
		lines = append(lines,
			fmt.Sprintf("tps %s (commit %s rollback %s) │ tup/s ret %s fetch %s ins %s upd %s del %s │ temp %s/s │ deadlocks/s %s",
				FmtRate(r.tps()), db("commits"), db("rollbacks"), db("tup_returned"), db("tup_fetched"), db("tup_inserted"),
				db("tup_updated"), db("tup_deleted"), FmtBytes(r.per("db", "temp_bytes")), db("deadlocks")),
			fmt.Sprintf("blks/s read %s hit %s%s │ WAL %s/s │ checkpoints/min %s │ buffers/s ckpt %s clean %s backend %s alloc %s",
				db("blks_read"), db("blks_hit"), hit, FmtBytes(r.per("wal_lsn")), FmtRate(r.checkpoints()*60),
				bgw("buf_ckpt"), bgw("buf_clean"), bgw("buf_backend"), bgw("buf_alloc")))
	}
	return append(lines, fmt.Sprintf("longest xact %s query %s │ lock waits %s │ oldest xmin age %s │ xid age %s (%s) │ autovacuum %s │ %s%s",
		FmtSecs(g.longestXact), FmtSecs(g.longestQuery), Disp(g.lockWaits), fmtCount(g.oldestXminAge),
		FmtNum(g.maxXidAge), FmtPct(g.xidPct()), Disp(g.autovacuum), lagText(&g),
		When(g.slots != 0, " │ slots %s inactive %s", Disp(g.slots), Disp(g.slotsInactive))))
}

func build(mode byte, s core.Server, showIdle bool) *Table {
	st := s.(*server)
	switch mode {
	case Queries:
		return queriesTable(st, showIdle)
	case Transactions:
		return txnsTable(st, showIdle)
	case Locks:
		return locksTable(st)
	case Waits:
		return waitsTable(st)
	case Status:
		return statusTable(st)
	case Buffers:
		return buffersTable(st)
	case Replication:
		return replTable(st)
	case IO:
		return ioTable(st, showIdle)
	case Statements:
		return statementsTable(st, showIdle)
	case Vacuum:
		return vacuumTable(st)
	}
	return databasesTable(st)
}

// --- A: 전체 서버 ---

func overviewHeader(servers []core.Server) []string {
	var up int
	var down []string
	var tps, conns, lockw float64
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
		conns += g.total
		lockw += g.lockWaiting
		if l := g.lag(); l != nil && (maxLag == nil || *l > *maxLag) {
			maxLag = l
		}
		if r := st.rates(); r != nil {
			tps += r.tps()
		}
	}
	waiting := len(servers) - up - len(down)
	lines := []string{fmt.Sprintf("%d servers │ %d up │ %d down%s │ total tps %s │ conns %s │ lock waiting %s │ max replication lag %s",
		len(servers), up, len(down), When(waiting > 0, " │ %d connecting", waiting), FmtRate(tps), FmtNum(conns), Disp(lockw),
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
			Col("Server", 26), Col("Role", 8), Col("Version", 8), NumCol("Up", 7), NumCol("Conns", 9),
			NumCol("TPS", 8), NumCol("Active", 6), NumCol("IdleTx", 6), NumCol("LockW", 5), NumCol("Hit%", 6),
			NumCol("WAL/s", 8), NumCol("LongTx", 7), NumCol("Lag", 7), NumCol("XidAge", 7), Col("Status", 0),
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
		var tps, wal, hit *float64
		if r := st.rates(); r != nil {
			a, b := r.tps(), r.per("wal_lsn")
			tps, wal, hit = &a, &b, r.hitRatio()
		}
		lag := g.lag()
		if st.Err == "" && (g.lockWaiting > 0 || OrZero(lag) >= 10 || g.longestXact >= 300 || g.xidPct() >= 50 || g.connPct() >= 90) {
			tone = Warn
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(st.Name), S(g.role()), S(g.version), NF(g.uptime, FmtSecs),
				N(g.total, Disp(g.total)+"/"+Disp(g.maxConns)), Opt(tps, FmtRate), NF(g.active, Disp),
				NF(g.idleInTxn, Disp), NF(g.lockWaiting, Disp), Opt(hit, Fmt1), Opt(wal, FmtBytes),
				NF(g.longestXact, FmtSecs), Opt(lag, FmtSecs), NF(g.maxXidAge, FmtNum), S(text),
			},
			Tone: tone, Title: "server " + st.Name, Server: i,
			Detail: st.status.Without("waits"), // 자주 바뀌는 큰 항목은 뺀다
		})
	}
	return t
}

// --- Q: 쿼리 목록 ---

func pidCell(id int64) Cell { return N(float64(id), strconv.FormatInt(id, 10)) }

func blockersCell(s *Session) Cell {
	if len(s.Blockers) == 0 {
		return Blank()
	}
	ids := make([]string, len(s.Blockers))
	for i, b := range s.Blockers {
		ids[i] = strconv.FormatInt(b, 10)
	}
	return N(float64(s.Blockers[0]), strings.Join(ids, ","))
}

func killTarget(pid int64, what string) *KillTarget {
	if pid <= 0 {
		return nil
	}
	return &KillTarget{ID: pid, What: what}
}

func queriesTable(st *server, showAll bool) *Table {
	t := &Table{
		Columns: []Column{
			NumCol("PID", 7), NumCol("Time", 7), Col("State", 10), Col("DB", 12), Col("User", 12), Col("App", 16),
			Col("Client", 15), Col("Wait", 22), NumCol("BlkBy", 7), NumCol("Xact", 7), Col("Query", 0),
		},
		DefaultSort: Desc(1),
	}
	hidden := 0
	for i := range st.sessions {
		o := &st.sessions[i]
		bg := o.isBackground()
		if bg && !showAll {
			hidden++
			continue
		}
		tone := Normal
		switch {
		case len(o.Blockers) > 0:
			tone = Bad
		case strings.HasPrefix(o.State, "idle in transaction"):
			if o.Secs >= 5 {
				tone = Warn
			}
		case o.Active && o.Secs >= 10 && isClient(o.BackendType):
			tone = Warn
		case bg:
			tone = Dim
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				pidCell(o.PID), NF(o.Secs, FmtSecs), S(shortState(o.State)), S(o.DB), S(o.User),
				S(appName(o.App, o.BackendType)), S(o.Client), S(o.Wait), blockersCell(o), Opt(o.XactSecs, FmtSecs), S(o.Text),
			},
			Tone: tone, Detail: o.Raw, Title: fmt.Sprintf("pid %d", o.PID), Kill: killTarget(o.PID, "session"),
		})
	}
	t.Title = fmt.Sprintf("%d backends%s │ k = terminate, x = cancel query", len(t.Rows),
		When(hidden > 0, " (%d idle/background hidden; i = show)", hidden))
	return t
}

// --- T: 트랜잭션 ---

func txnsTable(st *server, showAll bool) *Table {
	t := &Table{
		Columns: []Column{
			NumCol("PID", 7), Col("State", 10), NumCol("Open", 7), NumCol("Idle", 7), Col("XID", 10), NumCol("XminAge", 8),
			Col("DB", 12), Col("User", 12), Col("App", 16), Col("Client", 15), Col("Wait", 18), Col("Query", 0),
		},
		DefaultSort: Desc(2),
	}
	var idle, prepared, hidden int
	for i := range st.txns {
		x := &st.txns[i]
		if x.Prepared {
			prepared++
		} else if x.idle() {
			idle++
		}
		bg := !x.Prepared && !isClient(x.BackendType)
		if bg && !showAll {
			hidden++
			continue
		}
		tone := Normal
		switch {
		case x.OpenSecs >= 60:
			tone = Bad
		case x.OpenSecs >= 5:
			tone = Warn
		case bg:
			tone = Dim
		}
		pid, app, text := pidCell(x.PID), x.App, x.Text
		title := fmt.Sprintf("transaction of pid %d", x.PID)
		if x.Prepared {
			pid.Text, text, title = "2PC", "PREPARED gid="+x.GID, "prepared transaction "+x.GID
		} else if app == "" {
			app = shortBackend(x.BackendType)
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				pid, S(shortState(x.State)), NF(x.OpenSecs, FmtSecs), Opt(x.IdleSecs, FmtSecs), S(x.XID),
				Opt(x.XminAge, fmtCount), S(x.DB), S(x.User), S(app), S(x.Client), S(x.Wait), S(text),
			},
			Tone: tone, Detail: x.Raw, Title: title, Kill: killTarget(x.PID, "transaction"),
		})
	}
	t.Title = fmt.Sprintf("%d open transactions, %d idle in transaction%s%s │ k = terminate (rolls back)", len(t.Rows), idle,
		When(prepared > 0, ", %d prepared (2PC)", prepared), When(hidden > 0, ", %d background hidden (i = show)", hidden))
	return t
}

// --- L: 블로킹 체인 ---

func locksTable(st *server) *Table {
	t := &Table{Columns: []Column{
		Col("PID", 12), NumCol("BlkBy", 9), NumCol("Blocking", 8), NumCol("Time", 7), Col("State", 10), Col("Wait", 22),
		Col("LockType", 13), Col("Mode", 20), Col("Target", 24), Col("DB", 12), Col("User", 12), NumCol("Xact", 7), Col("Query", 0),
	}}
	heads := 0
	for _, b := range blockingChains(st.sessions) {
		o := &st.sessions[b.Index]
		pid, tone := pidCell(o.PID), Normal
		if b.Depth == 0 {
			tone = Bad // 체인의 머리: 원인
			if b.Blocking > 0 {
				heads++
			}
		} else {
			pid.Text = strings.Repeat("  ", b.Depth) + "└ " + pid.Text
			if o.Secs >= 5 {
				tone = Warn
			}
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				pid, blockersCell(o), N(float64(b.Blocking), When(b.Blocking > 0, "%d", b.Blocking)), NF(o.Secs, FmtSecs),
				S(shortState(o.State)), S(o.Wait), S(o.LockType), S(o.LockMode), S(o.LockTarget), S(o.DB), S(o.User),
				Opt(o.XactSecs, FmtSecs), S(o.Text),
			},
			Tone: tone, Detail: o.Raw, Title: fmt.Sprintf("pid %d", o.PID), Kill: killTarget(o.PID, "session"),
		})
	}
	t.Title = fmt.Sprintf("%d backends in %d blocking chains (head blocker first)", len(t.Rows), heads)
	if r := st.rates(); r != nil {
		t.Title += " │ deadlocks/s " + FmtRate(r.per("db", "deadlocks"))
	}
	return t
}

// --- W: 대기 이벤트 표본 ---

// PostgreSQL에는 누적 대기 통계가 없으므로 갱신마다 pg_stat_activity를 표본 추출한다.
// 키는 "wait_event_type:wait_event", 대기 중이 아닌 실행 중 백엔드는 "CPU".
func waitsTable(st *server) *Table {
	t := &Table{
		Title: "wait events (sampled from pg_stat_activity every refresh)",
		Columns: []Column{
			Col("Type", 10), Col("Event", 30), NumCol("Now", 5), NumCol("Avg", 7), NumCol("Max", 5), NumCol("Share", 7), NumCol("Seen%", 7),
		},
		DefaultSort: Desc(3),
	}
	n := float64(len(st.waits))
	if n == 0 {
		return t
	}
	type stat struct{ sum, max, seen float64 }
	stats := map[string]*stat{}
	grand, now := 0.0, 0.0
	for i, smp := range st.waits {
		for _, k := range smp.Keys() {
			v := smp.Num(k)
			x := stats[k]
			if x == nil {
				x = &stat{}
				stats[k] = x
			}
			x.sum += v
			x.max = max(x.max, v)
			if v > 0 {
				x.seen++
			}
			grand += v
			if i == 0 {
				now += v
			}
		}
	}
	for _, k := range slices.Sorted(maps.Keys(stats)) {
		x, cur := stats[k], st.waits[0].Num(k)
		typ, event, _ := strings.Cut(k, ":")
		tone := Normal
		if k == "CPU" {
			event, tone = "(running, not waiting)", Good
		} else if typ == "Lock" {
			tone = Warn
		}
		if cur == 0 {
			tone = Dim
		}
		avg := x.sum / n
		t.Rows = append(t.Rows, Row{Tone: tone, Cells: []Cell{
			S(typ), S(event), NF(cur, Disp), N(avg, fmt.Sprintf("%.2f", avg)), NF(x.max, Disp),
			NF(Pct(x.sum, grand), FmtPct), NF(Pct(x.seen, n), FmtPct),
		}})
	}
	secs := 0.0
	for _, d := range st.waitDts {
		secs += d
	}
	t.Title = fmt.Sprintf("%s backends active now │ averages over the last %d samples%s; avg = average active sessions",
		Disp(now), len(st.waits), When(secs > 0, " (%s)", FmtSecs(secs)))
	return t
}

// --- S: 시간별 상태 ---

// statusRow는 S 모드의 한 줄이다. 이력이 길어도 원본 표본을 붙잡지 않게 미리 만들어 둔다.
func statusRow(at time.Time, r *rates, g gauges) Row {
	db := func(k string) Cell { return NF(r.per("db", k), FmtRate) }
	tone := Normal
	if g.lockWaiting > 0 || r.per("db", "deadlocks") > 0 {
		tone = Warn
	}
	return Row{Tone: tone, Cells: []Cell{
		S(at.Format("15:04:05")), NF(r.tps(), FmtRate), db("commits"), db("rollbacks"), db("tup_returned"), db("tup_fetched"),
		db("tup_inserted"), db("tup_updated"), db("tup_deleted"), NF(g.total, Disp), NF(g.active, Disp), NF(g.idleInTxn, Disp),
		NF(g.lockWaiting, Disp), Opt(r.hitRatio(), Fmt1), db("blks_read"), NF(r.per("wal_lsn"), FmtBytes),
		NF(r.per("db", "temp_bytes"), FmtBytes), db("deadlocks"), NF(r.checkpoints(), FmtRate),
	}}
}

func statusTable(st *server) *Table {
	return &Table{
		Title: "one row per refresh, newest first; rates are per second",
		Columns: []Column{
			Col("Time", 8), NumCol("tps", 7), NumCol("commit", 7), NumCol("rollbk", 6), NumCol("ret", 7), NumCol("fetch", 7),
			NumCol("ins", 6), NumCol("upd", 6), NumCol("del", 6), NumCol("conn", 5), NumCol("act", 4), NumCol("idlTx", 5),
			NumCol("lockW", 5), NumCol("hit%", 5), NumCol("blkRd", 6), NumCol("WAL", 7), NumCol("temp", 7), NumCol("dlck", 5), NumCol("ckpt", 5),
		},
		Rows: slices.Clone(st.history), Fixed: true,
	}
}

// --- B: 버퍼 / 체크포인트 / WAL ---

func buffersTable(st *server) *Table {
	t := &Table{
		Title:   "shared buffers, background writer, checkpointer and WAL (totals since stats reset)",
		Columns: []Column{Col("Metric", 44), NumCol("Total", 26), NumCol("Rate", 16)},
		Fixed:   true,
	}
	cur := st.status
	if cur == nil {
		return t
	}
	g, r := newGauges(cur), st.rates()
	row := func(tone Tone, name, value, rate string) {
		t.Rows = append(t.Rows, Row{Cells: []Cell{S(name), S(value), S(rate)}, Tone: tone})
	}
	const (
		blocks = 1 << iota // 블록 수: 바이트로도 보여 준다
		alert              // 늘고 있으면 경고
	)
	rate := func(flags int, name, group, key string) {
		total, text, tone := "n/a", "", Normal
		if v := cur.OptNum(group, key); v != nil {
			total = FmtNum(*v)
			if flags&blocks != 0 {
				total += " (" + FmtBytes(*v*g.blockSize) + ")"
			}
		}
		if r != nil {
			v := r.per(group, key)
			if flags&blocks != 0 {
				text = FmtBytes(v*g.blockSize) + "/s"
			} else {
				text = FmtRate(v) + "/s"
			}
			if flags&alert != 0 && v > 0 {
				tone = Warn
			}
		}
		row(tone, name, total, text)
	}
	bytesPerSec := func(path ...string) (string, float64) {
		if r == nil {
			return "", 0
		}
		v := r.per(path...)
		return FmtBytes(v) + "/s", v
	}

	hitNow, ratio := "", g.hitRatio
	if r != nil {
		if h := r.hitRatio(); h != nil {
			hitNow, ratio = FmtPct(*h)+" now", *h
		}
	}
	row(Normal, "shared_buffers", FmtBytes(g.sharedBuffers), "")
	row(WarnIf(ratio < 90), "buffer hit ratio (since stats reset)", FmtPct(g.hitRatio), hitNow)
	rate(blocks, "blocks read (from OS / disk)", "db", "blks_read")
	rate(blocks, "blocks hit (shared buffers)", "db", "blks_hit")
	rate(0, "block read time ms (track_io_timing)", "db", "blk_read_time")
	rate(0, "block write time ms", "db", "blk_write_time")
	rate(0, "checkpoints timed", "bgw", "ckpt_timed")
	rate(alert, "checkpoints requested", "bgw", "ckpt_req") // 잦으면 max_wal_size가 작다
	rate(0, "checkpoint write time ms", "bgw", "ckpt_write_ms")
	rate(0, "checkpoint sync time ms", "bgw", "ckpt_sync_ms")
	rate(blocks, "buffers written by checkpointer", "bgw", "buf_ckpt")
	rate(blocks, "buffers written by bgwriter", "bgw", "buf_clean")
	rate(alert, "bgwriter stopped (maxwritten_clean)", "bgw", "maxwritten_clean")
	if cur.Num("version_num") < 170000 {
		// 백엔드가 직접 쓰는 일이 많으면 shared_buffers / bgwriter가 부족하다.
		rate(blocks, "buffers written by backends", "bgw", "buf_backend")
	}
	rate(blocks, "buffers allocated", "bgw", "buf_alloc")
	wal, _ := bytesPerSec("wal_lsn")
	row(Normal, "WAL generated", "", wal)
	if cur.Get("walstat") != nil {
		rate(0, "WAL records", "walstat", "wal_records")
		rate(0, "WAL full page images", "walstat", "wal_fpi")
		rate(alert, "WAL buffers full (wal_buffers too small)", "walstat", "wal_buffers_full")
	}
	rate(0, "temp files", "db", "temp_files")
	temp, tempRate := bytesPerSec("db", "temp_bytes")
	row(WarnIf(tempRate > 0), "temp bytes", FmtBytes(cur.Num("db", "temp_bytes")), temp)
	for _, kv := range st.settings {
		row(Dim, "setting "+kv[0], kv[1], "")
	}
	return t
}

// --- R: 복제 ---

func replTone(m *ReplRow) Tone {
	lag := OrZero(m.ReplayLag)
	switch {
	case m.Kind == "slot" && m.Active:
		return Normal
	case m.Kind == "slot" && OrZero(m.Retained) >= 1<<30:
		return Bad
	case m.Kind == "slot":
		return Warn
	case m.State != "streaming" && m.Kind == "receiver":
		return Bad
	case m.State != "streaming":
		return Warn
	case lag >= 60:
		return Bad
	case lag >= 10:
		return Warn
	}
	return Good
}

func replTable(st *server) *Table {
	t := &Table{Title: "replication", Columns: []Column{
		Col("Type", 8), Col("Name", 20), Col("Address", 22), Col("State", 10), Col("Sync", 9), NumCol("Sent", 8), NumCol("Write", 8),
		NumCol("Flush", 8), NumCol("Replay", 8), NumCol("WrLag", 7), NumCol("ReplayLag", 9), NumCol("Retained", 9),
	}}
	rp := st.repl
	if rp == nil {
		return t
	}
	if rp.Err != "" {
		t.Title = "not available: " + rp.Err
		return t
	}
	counts := map[string]int{}
	var kinds []string
	for i := range rp.Rows {
		m := &rp.Rows[i]
		if counts[m.Kind]++; counts[m.Kind] == 1 {
			kinds = append(kinds, m.Kind)
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(m.Kind), S(m.Name), S(m.Addr), S(m.State), S(m.Sync), Opt(m.Sent, FmtBytes), Opt(m.Write, FmtBytes),
				Opt(m.Flush, FmtBytes), Opt(m.Replay, FmtBytes), Opt(m.WriteLag, FmtSecs), Opt(m.ReplayLag, FmtSecs), Opt(m.Retained, FmtBytes),
			},
			Tone: replTone(m), Detail: m.Raw, Title: m.Kind + " " + m.Name,
		})
	}
	parts := make([]string, len(kinds))
	for i, k := range kinds {
		parts[i] = fmt.Sprintf("%d %s%s", counts[k], k, When(counts[k] != 1, "s"))
	}
	if len(parts) == 0 {
		parts = []string{"no replicas, slots or wal receiver"}
	}
	t.Title = fmt.Sprintf("this server is a %s │ %s", rp.Role, strings.Join(parts, ", "))
	return t
}

// --- I: 테이블 I/O와 활동 ---

func idleHidden(n int) string { return When(n > 0, " (%d idle hidden; i = show all)", n) }

func ioTable(st *server, showAll bool) *Table {
	t := &Table{
		Columns: []Column{
			Col("Table", 0), NumCol("Seq/s", 7), NumCol("SeqTup/s", 9), NumCol("Idx/s", 7), NumCol("IdxTup/s", 9), NumCol("Ins/s", 7),
			NumCol("Upd/s", 7), NumCol("HOT", 4), NumCol("Del/s", 7), NumCol("Read/s", 8), NumCol("Hit%", 5), NumCol("Live", 7),
			NumCol("Dead", 7), NumCol("Dead%", 5),
		},
		DefaultSort: Desc(11),
	}
	ready := st.tables.Ready
	bs, hidden := newGauges(st.status).blockSize, 0
	for _, x := range st.tables.Rows {
		if !showAll && ready && tableActivity(x) == 0 {
			hidden++
			continue
		}
		per := func(k string) Cell { return NF(x.R[k], FmtRate) }
		rd, hit := blksRead(x), blksHit(x)
		tone := Normal
		if rd*bs >= 50<<20 || (x.R["seq_scan"] > 0 && x.R["seq_tup_read"] > 100000) { // 많은 읽기, 큰 순차 스캔
			tone = Warn
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(x.Row.Name), per("seq_scan"), per("seq_tup_read"), per("idx_scan"), per("idx_tup_fetch"), per("n_tup_ins"),
				per("n_tup_upd"), Opt(OptPct(x.R["n_tup_hot_upd"], x.R["n_tup_upd"]), percent0), per("n_tup_del"),
				NF(rd*bs, FmtBytes), Opt(OptPct(hit, rd+hit), Fmt1), NF(x.Row.Live, FmtNum), NF(x.Row.Dead, FmtNum),
				NF(Pct(x.Row.Dead, x.Row.Live+x.Row.Dead), Fmt1),
			},
			Tone: tone, Detail: x.Row.Raw, Title: "table " + x.Row.Name,
		})
	}
	t.Title = fmt.Sprintf("tables in database '%s'", st.status.Str("dbname"))
	if ready {
		t.DefaultSort = Desc(2)
		t.Title += ", per second over the last interval" + idleHidden(hidden)
	} else {
		t.Title += " — collecting baseline… (rates appear after the second sample)"
	}
	return t
}

// --- P: pg_stat_statements ---

func statementsTable(st *server, showAll bool) *Table {
	t := &Table{
		Columns: []Column{
			NumCol("Calls/s", 8), NumCol("Time/s", 8), NumCol("AvgTime", 9), NumCol("Rows/s", 8), NumCol("Calls", 8), NumCol("Total", 7),
			NumCol("Hit%", 5), NumCol("TempBlk", 7), Col("DB", 12), Col("User", 12), Col("Query", 0),
		},
		DefaultSort: Desc(5),
	}
	hidden := 0
	for _, q := range st.queries.Rows {
		if !showAll && st.queries.Ready && q.R["calls"] == 0 {
			hidden++
			continue
		}
		c, avg, tone := q.Row.c, 0.0, Normal
		if c["calls"] != 0 {
			avg = c["total_ms"] / c["calls"]
		}
		if q.R["total_ms"] >= 500 { // 1000 = 백엔드 1개가 계속 일함
			tone = Warn
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				NF(q.R["calls"], FmtRate), NF(q.R["total_ms"], FmtRate), NF(avg, FmtMs), NF(q.R["rows"], FmtRate), NF(c["calls"], FmtNum),
				N(c["total_ms"], FmtSecs(c["total_ms"]/1000)), Opt(OptPct(c["shared_blks_hit"], c["shared_blks_hit"]+c["shared_blks_read"]), Fmt1),
				NF(c["temp_blks_written"], FmtNum), S(q.Row.DB), S(q.Row.User), S(q.Row.Text),
			},
			Tone: tone, Detail: q.Row.Raw, Title: "queryid " + q.Row.Raw.Str("queryid"),
		})
	}
	switch {
	case st.queriesErr != "":
		t.Title = "not available: " + st.queriesErr
	case st.queries.Ready:
		t.DefaultSort = Desc(1)
		t.Title = "top 200 statements by total time; rates over the last interval (min 5s)" + idleHidden(hidden)
	default:
		t.Title = "top 200 statements by total time (rates appear after the second sample, ≥5s)"
	}
	return t
}

// --- D: 데이터베이스 ---

func databasesTable(st *server) *Table {
	t := &Table{
		Columns: []Column{
			Col("Database", 0), NumCol("Size", 8), NumCol("Conns", 5), NumCol("Limit", 5), NumCol("TPS", 7), NumCol("Rollbk/s", 8),
			NumCol("Read/s", 8), NumCol("Hit%", 5), NumCol("Ret/s", 7), NumCol("Temp/s", 7), NumCol("Dlocks", 6), NumCol("Confl", 5),
			NumCol("XidAge", 7), NumCol("Frz%", 6),
		},
		DefaultSort: Desc(1),
	}
	g := newGauges(st.status)
	freeze, total := g.freeze(), 0.0
	for _, x := range st.dbs.Rows {
		db := x.Row
		total += OrZero(db.Size)
		rd, hit := x.R["blks_read"], x.R["blks_hit"]
		tone := Normal
		switch {
		case db.XidAge >= 1_500_000_000:
			tone = Bad
		case db.XidAge >= freeze:
			tone = Warn
		case !db.AllowConn || db.Template:
			tone = Dim
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(db.Name), Opt(db.Size, FmtBytes), NF(db.Backends, Disp), N(float64(db.ConnLimit), When(db.ConnLimit >= 0, "%d", db.ConnLimit)),
				NF(x.R["xact_commit"]+x.R["xact_rollback"], FmtRate), NF(x.R["xact_rollback"], FmtRate), NF(rd*g.blockSize, FmtBytes),
				Opt(OptPct(hit, rd+hit), Fmt1), NF(x.R["tup_returned"], FmtRate), NF(x.R["temp_bytes"], FmtBytes),
				NF(db.c["deadlocks"], FmtNum), NF(db.c["conflicts"], FmtNum), NF(db.XidAge, FmtNum), NF(Pct(db.XidAge, freeze), FmtPct),
			},
			Tone: tone, Detail: db.Raw, Title: "database " + db.Name,
		})
	}
	t.Title = fmt.Sprintf("%d databases, %s │ rates per second │ Frz%% = xid age / autovacuum_freeze_max_age (%s)%s", len(t.Rows),
		FmtBytes(total), FmtNum(freeze), When(!st.dbs.Ready && len(t.Rows) > 0, " │ rates appear after the second sample"))
	return t
}

// --- V: vacuum ---

func vacuumTable(st *server) *Table {
	// 정렬 기본값 없음 = 쿼리 순서: 진행 중인 vacuum 먼저, 그다음 dead tuple 많은 순
	t := &Table{Columns: []Column{
		Col("Table", 30), NumCol("Size", 8), NumCol("Live", 7), NumCol("Dead", 7), NumCol("Dead%", 6), NumCol("ModAnlz", 7),
		NumCol("LastVac", 8), NumCol("LastAnlz", 8), NumCol("AutoVac", 7), NumCol("XidAge", 7), NumCol("Frz%", 6), Col("Vacuum in progress", 0),
	}}
	ago := func(v *float64) Cell {
		if v == nil {
			return N(1e12, "never")
		}
		return NF(*v, FmtSecs)
	}
	g := newGauges(st.status)
	freeze, running := g.freeze(), 0
	for i := range st.vacuum {
		v := &st.vacuum[i]
		vac, tone := "", Normal
		switch {
		case v.PID != 0:
			running++
			tone = Good
			vac = fmt.Sprintf("%s pid %d: %s %s", pick(v.Auto, "autovacuum", "VACUUM"), v.PID, v.Phase, percent0(v.Pct))
			if v.Secs != nil {
				vac += " (" + FmtSecs(*v.Secs) + ")"
			}
		case v.XidAge >= freeze:
			tone = Bad
		case v.deadPct() >= 20 && v.Dead >= 10000:
			tone = Warn
		}
		t.Rows = append(t.Rows, Row{
			Cells: []Cell{
				S(v.Name), Opt(v.Size, FmtBytes), NF(v.Live, FmtNum), NF(v.Dead, FmtNum), NF(v.deadPct(), Fmt1), NF(v.Mod, FmtNum),
				ago(v.LastVacuum), ago(v.LastAnalyze), NF(v.AutovacuumCount, FmtNum), NF(v.XidAge, FmtNum), NF(Pct(v.XidAge, freeze), FmtPct), S(vac),
			},
			Tone: tone, Detail: v.Raw, Title: "table " + v.Name,
		})
	}
	t.Title = fmt.Sprintf("tables in database '%s' by dead tuples │ %d vacuums running here, %s autovacuum workers on the server │ last vacuum / analyze = age",
		st.status.Str("dbname"), running, Disp(g.autovacuum))
	return t
}
