package mysql

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

const (
	digestsMinInterval = 5 * time.Second // 다이제스트 테이블은 크므로 최소 5초 간격으로만 조회한다
	variablesCache     = time.Minute
	schemasCache       = 30 * time.Second
)

// Collector는 서버 하나에 대한 연결과 수집이다. 한 번에 한 고루틴만 사용한다.
// 연결이 끊기면 다음 수집 때 다시 접속한다.
type Collector struct {
	opts   ConnectOpts
	conn   *conn
	replay func(sql string) ([][]*grid.Doc, error) // 테스트용: 서버 대신 쓴다

	myID      int64
	vars      *grid.Doc
	varsAt    time.Time
	digestsAt time.Time
	schemas   []Schema
	schemasAt time.Time

	// 서버 버전에 따라 고른 문장. 처음 성공한 것을 계속 쓴다.
	lockSQL, replSQL, processSQL string
	// 이 서버에서 쓸 수 없는 조회
	noMetrics, noGroup, noMDL bool
}

func NewCollector(o ConnectOpts) *Collector { return &Collector{opts: o} }

func (c *Collector) Close() {
	if c.conn != nil {
		c.conn.Close()
		c.conn = nil
	}
}

// collectError는 원래 오류를 유지하면서 메시지를 한 줄로 정리한다.
type collectError struct {
	what string
	err  error
}

func (e collectError) Error() string { return e.what + ": " + shortErr(e.err) }
func (e collectError) Unwrap() error { return e.err }

func (c *Collector) connect(ctx context.Context) error {
	if c.conn != nil {
		return nil
	}
	conn, err := openConn(ctx, c.opts)
	if err != nil {
		return collectError{"cannot connect", err}
	}
	c.conn = conn
	return nil
}

func (c *Collector) sets(ctx context.Context, what, text string) ([][]*grid.Doc, error) {
	var sets [][]*grid.Doc
	var err error
	if c.replay != nil {
		sets, err = c.replay(text)
	} else {
		if err := c.connect(ctx); err != nil {
			return nil, err
		}
		if sets, err = c.conn.query(ctx, text); err != nil && connectionLost(err) {
			c.Close()
		}
	}
	if err != nil {
		return nil, collectError{what + " failed", err}
	}
	return sets, nil
}

func (c *Collector) query(ctx context.Context, what, text string) ([]*grid.Doc, error) {
	sets, err := c.sets(ctx, what, text)
	if err != nil || len(sets) == 0 {
		return nil, err
	}
	return sets[0], nil
}

// firstOf는 문장을 차례로 시도해 처음 성공한 것을 쓴다 (버전마다 이름이 다르다).
// chosen이 있으면 이미 고른 문장만 쓰고, 새로 고르면 기억한다. 연결이 끊겼거나 권한이 없으면 바로 멈춘다.
func (c *Collector) firstOf(ctx context.Context, what string, chosen *string, texts ...string) ([]*grid.Doc, error) {
	if *chosen != "" {
		texts = []string{*chosen}
	}
	var err error
	for _, t := range texts {
		var rows []*grid.Doc
		if rows, err = c.query(ctx, what, t); err == nil {
			*chosen = t
			return rows, nil
		}
		if n := errorNumber(err); connectionLost(err) || n == 1227 || n == 1142 {
			break
		}
	}
	return nil, err
}

// optional은 없어도 되는 조회다. 서버가 거절하면 *off를 켜고 다시 묻지 않는다. 연결 오류만 돌려준다.
func (c *Collector) optional(ctx context.Context, what, text string, off *bool) ([]*grid.Doc, error) {
	if *off {
		return nil, nil
	}
	rows, err := c.query(ctx, what, text)
	if err != nil && !connectionLost(err) {
		*off, err = true, nil
	}
	return rows, err
}

// --- 상태 ---

func (c *Collector) serverStatus(ctx context.Context, binlog bool) (*sample, error) {
	sets, err := c.sets(ctx, "status query", sql("status"))
	if err != nil {
		return nil, err
	}
	if len(sets) < 2 || len(sets[0]) == 0 {
		return nil, errors.New("status query failed: no rows")
	}
	d, status := sets[0][0], grid.NewDoc()
	if ts := d.OptNum("ts"); ts != nil {
		d.Set("ts", *ts)
	}
	for _, r := range sets[1] {
		status.Set(r.Str("Variable_name"), r.Get("Value"))
	}
	d.Set("status", status)
	c.myID = int64(d.Num("my_id"))
	if err := c.variables(ctx); err != nil {
		return nil, err
	}
	d.Set("vars", c.vars)

	rows, err := c.optional(ctx, "InnoDB metrics query", sql("metrics"), &c.noMetrics)
	if err != nil {
		return nil, err
	}
	metrics := grid.NewDoc()
	for _, r := range rows {
		m := r.Lower()
		if strings.EqualFold(m.Str("status"), "enabled") || m.Num("enabled") == 1 { // MariaDB는 ENABLED 컬럼
			metrics.Set(m.Str("name"), m.Num("count"))
		}
	}
	d.Set("metrics", metrics)
	s := &sample{doc: d}
	s.repl, err = c.replStatus(ctx, int(d.Num("replicas")), binlog)
	return s, err
}

func (c *Collector) variables(ctx context.Context) error {
	if c.vars != nil && time.Since(c.varsAt) < variablesCache {
		return nil
	}
	rows, err := c.query(ctx, "variables query", sql("variables"))
	if err != nil {
		return err
	}
	c.vars, c.varsAt = grid.NewDoc(), time.Now()
	for _, r := range rows {
		c.vars.Set(strings.ToLower(r.Str("Variable_name")), r.Get("Value"))
	}
	return nil
}

func (c *Collector) replStatus(ctx context.Context, replicas int, binlog bool) (*ReplStatus, error) {
	out := &ReplStatus{Replicas: replicas}
	first := "SHOW REPLICA STATUS"
	if strings.Contains(strings.ToLower(c.vars.Str("version")), "mariadb") {
		first = "SHOW ALL SLAVES STATUS"
	}
	rows, err := c.firstOf(ctx, "replica status", &c.replSQL, mark+first, mark+"SHOW SLAVE STATUS")
	if err != nil {
		if connectionLost(err) {
			return nil, err
		}
		out.Err = "replica status: " + shortErr(err)
	}
	out.Channels = grid.MapRows(rows, newChannel)

	if rows, err = c.optional(ctx, "group members query", sql("group_members"), &c.noGroup); err != nil {
		return nil, err
	}
	uuid := c.vars.Str("server_uuid")
	members := grid.MapRows(rows, func(d *grid.Doc) Member { return newMember(d, uuid) })
	// 플러그인만 설치돼 있고 그룹에 들어가지 않은 상태(OFFLINE 한 줄)는 무시한다.
	if slices.ContainsFunc(members, func(m Member) bool { return m.State != "OFFLINE" && m.State != "" }) {
		out.Members = members
	}
	if binlog {
		var chosen string
		rows, err := c.firstOf(ctx, "binary log status", &chosen, mark+"SHOW BINARY LOG STATUS", mark+"SHOW MASTER STATUS")
		if err != nil && connectionLost(err) {
			return nil, err
		}
		if len(rows) > 0 {
			out.Binlog = rows[0]
		}
	}
	return out, nil
}

func (c *Collector) Ping(ctx context.Context) error {
	_, err := c.serverStatus(ctx, false)
	return err
}

// --- 모드별 수집 ---

func (c *Collector) Collect(ctx context.Context, mode byte, showIdle bool) (core.Snapshot, error) {
	status, err := c.serverStatus(ctx, mode == Replication)
	if err != nil {
		return nil, err
	}
	s := &Snapshot{mode: mode, status: status}
	if err := c.collectMode(ctx, s); err != nil {
		if connectionLost(err) {
			return nil, err // 서버 오류로 보고한다
		}
		s.err = err.Error() // 상태는 정상이므로 이 모드만 쓸 수 없다고 알린다
	}
	s.taken = time.Now()
	return s, nil
}

func (c *Collector) collectMode(ctx context.Context, s *Snapshot) (err error) {
	var rows []*grid.Doc
	switch s.mode {
	case Queries, Users:
		s.sessions, err = c.sessions(ctx)
		s.hasSessions = err == nil
	case Locks:
		s.sessions, err = c.lockSessions(ctx)
		s.hasSessions = err == nil
	case Transactions:
		rows, err = c.query(ctx, "transactions query", sql("txns"))
		s.txns = slices.DeleteFunc(grid.MapRows(rows, newTxn), func(t Txn) bool { return t.Thread == c.myID })
		s.hasTxns = err == nil
	case Deadlocks:
		var text string
		if text, err = c.innodbStatus(ctx); err == nil {
			s.deadlock = parseDeadlock(text)
		}
	case Buffers:
		text, err := c.innodbStatus(ctx)
		if err != nil && connectionLost(err) {
			return err
		}
		s.innodb = innodbSections(text)
		if err != nil {
			s.innodb["error"] = err.Error()
		}
	case Waits:
		rows, err = c.query(ctx, "wait events query", sql("waits"))
		s.waits, s.hasWaits = grid.MapRows(rows, newEvent), err == nil
	case IO:
		rows, err = c.query(ctx, "file I/O query", sql("files"))
		s.files, s.hasFiles = grid.MapRows(rows, newFile), err == nil
	case Digests:
		if time.Since(c.digestsAt) >= digestsMinInterval {
			rows, err = c.query(ctx, "statement digest query", sql("digests"))
			s.digests, s.hasDigests = grid.MapRows(rows, newDigest), err == nil
			c.digestsAt = time.Now()
		}
	case Schemas:
		if c.schemas == nil || time.Since(c.schemasAt) >= schemasCache { // 테이블이 많으면 무겁다
			if rows, err = c.query(ctx, "tables query", sql("tables")); err != nil {
				return err
			}
			c.schemas, c.schemasAt = groupSchemas(grid.MapRows(rows, newTable)), time.Now()
		}
		s.schemas, s.hasSchemas = c.schemas, true
	}
	return err
}

func (c *Collector) innodbStatus(ctx context.Context) (string, error) {
	rows, err := c.query(ctx, "SHOW ENGINE INNODB STATUS", mark+"SHOW ENGINE INNODB STATUS")
	if err != nil || len(rows) == 0 {
		return "", err
	}
	return strings.ReplaceAll(rows[0].Str("Status"), "\r\n", "\n"), nil
}

// sessions는 processlist에 열린 InnoDB 트랜잭션 요약을 붙인 것이다. innotop처럼 자기 연결은 숨긴다.
func (c *Collector) sessions(ctx context.Context) ([]Session, error) {
	// performance_schema 쪽은 information_schema.PROCESSLIST를 쓸 수 없을 때 (8.0.22+)
	rows, err := c.firstOf(ctx, "processlist query", &c.processSQL, sql("processlist"), sql("processlist_ps"))
	if err != nil {
		return nil, err
	}
	out := slices.DeleteFunc(grid.MapRows(rows, newSession), func(s Session) bool { return s.ID == c.myID })
	if rows, err = c.query(ctx, "InnoDB transactions query", sql("trx_brief")); err != nil && connectionLost(err) {
		return nil, err
	}
	byID := map[int64]*Session{}
	for i := range out {
		byID[out[i].ID] = &out[i]
	}
	for _, r := range rows { // 권한이 없으면 비어 있다
		d := r.Lower()
		s := byID[int64(d.Num("trx_mysql_thread_id"))]
		if s == nil {
			continue
		}
		if now, started := d.Time("now"), d.Time("trx_started"); !now.IsZero() && !started.IsZero() {
			secs := secsBetween(now, started)
			s.TrxSecs = &secs
		}
		s.TrxState, s.RowsLocked, s.RowsModified = d.Str("trx_state"), d.Num("trx_rows_locked"), d.Num("trx_rows_modified")
	}
	return out, nil
}

func (c *Collector) lockWaits(ctx context.Context) ([]LockWait, error) {
	// 8.0+는 performance_schema.data_lock_waits, 5.7과 MariaDB는 information_schema.INNODB_LOCK_WAITS
	rows, err := c.firstOf(ctx, "lock waits query", &c.lockSQL, sql("lock_waits_80"), sql("lock_waits_57"))
	if err != nil && connectionLost(err) {
		return nil, err
	}
	waits := grid.MapRows(rows, newLockWait)
	if rows, err = c.optional(ctx, "metadata locks query", sql("mdl"), &c.noMDL); err != nil {
		return nil, err
	}
	return append(waits, mdlWaits(rows)...), nil
}

// lockSessions는 락 대기에 관련된 세션이다 (대기 중이거나 누군가를 막고 있는 세션).
func (c *Collector) lockSessions(ctx context.Context) ([]Session, error) {
	sessions, err := c.sessions(ctx)
	if err != nil {
		return nil, err
	}
	waits, err := c.lockWaits(ctx)
	if err != nil {
		return nil, err
	}
	attachWaits(sessions, waits)
	involved := map[int64]bool{}
	for _, w := range waits {
		involved[w.Waiting], involved[w.Blocking] = true, true
	}
	var out []Session
	for _, s := range sessions {
		// performance_schema가 꺼져 있으면(MariaDB 기본값) 메타데이터 락 정보가 없다.
		// processlist 상태로 대기 중인 스레드만이라도 보여 준다 (막는 쪽은 알 수 없음).
		if !involved[s.ID] && strings.HasPrefix(s.State, "Waiting for") && strings.Contains(s.State, "metadata lock") {
			s.LockKind, s.LockMode, s.LockData, s.WaitSecs = "MDL", "?", "blocker unknown (performance_schema is off)", s.Secs
			involved[s.ID] = true
		}
		if involved[s.ID] {
			out = append(out, s)
		}
	}
	return out, nil
}

// topology는 복제 토폴로지의 다른 서버들이다. Group Replication이면 시드를 포함한 멤버 전부(group = true),
// 아니면 SHOW REPLICAS의 복제본들이다 (report_host가 설정돼 있어야 보인다).
func (c *Collector) topology(ctx context.Context) (nodes []Member, group bool, err error) {
	s, err := c.serverStatus(ctx, false)
	if err != nil {
		return nil, false, err
	}
	if len(s.repl.Members) > 0 {
		for _, m := range s.repl.Members {
			if m.Host != "" && m.State != "OFFLINE" {
				nodes = append(nodes, m)
			}
		}
		return nodes, true, nil
	}
	var chosen string
	rows, err := c.firstOf(ctx, "replica list", &chosen, mark+"SHOW REPLICAS", mark+"SHOW SLAVE HOSTS")
	for _, r := range rows {
		if h := r.Str("Host"); h != "" {
			nodes = append(nodes, Member{Host: h, Port: int64(r.Num("Port"))})
		}
	}
	return nodes, false, err
}

func (c *Collector) Kill(ctx context.Context, t grid.KillTarget) (string, error) {
	if t.ID <= 0 {
		return "", fmt.Errorf("invalid thread id %d", t.ID)
	}
	if err := c.connect(ctx); err != nil {
		return "", err
	}
	stmt, proc, note := "KILL CONNECTION", "mysql.rds_kill", "an open transaction is rolled back"
	if t.Action == "query" {
		stmt, proc, note = "KILL QUERY", "mysql.rds_kill_query", "the connection stays open"
	}
	_, err := c.conn.query(ctx, fmt.Sprintf("%s %d", stmt, t.ID))
	if err == nil {
		return fmt.Sprintf("%s %d sent (%s)", strings.TrimSuffix(stmt, " CONNECTION"), t.ID, note), nil
	}
	// Amazon RDS / Aurora: 다른 사용자의 스레드는 mysql.rds_kill로 끊는다.
	if n := errorNumber(err); n == 1095 || n == 1227 {
		call := fmt.Sprintf("CALL %s(%d)", proc, t.ID)
		if _, e := c.conn.query(ctx, call); e == nil {
			return call + " sent", nil
		} else if connectionLost(e) {
			c.Close()
		}
	} else if connectionLost(err) {
		c.Close()
	}
	return "", errors.New(shortErr(err))
}
