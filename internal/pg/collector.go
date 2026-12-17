package pg

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"

	"github.com/jackc/pgx/v5/pgconn"
)

const (
	minVersion            = 100000          // PostgreSQL 10 (backend_type, pg_current_wal_lsn)
	statementsMinInterval = 5 * time.Second // pg_stat_statements는 크므로 최소 5초 간격으로만 조회한다
	dbSizesCache          = 10 * time.Second
	settingsCache         = time.Minute
	pgssCache             = time.Minute
)

// Collector는 서버 하나에 대한 연결과 수집이다. 한 번에 한 고루틴만 사용한다.
// 연결이 끊기면 다음 수집 때 다시 접속한다.
type Collector struct {
	opts    ConnectOpts
	conn    *pgconn.PgConn
	version int
	replay  func(what string) ([]*grid.Doc, error) // 테스트용: 서버 대신 쓴다

	statementsAt time.Time
	pgssAt       time.Time
	pgssSchema   string // ""이면 확장이 없다
	sizesAt      time.Time
	sizes        map[int64]any
	settingsAt   time.Time
	settings     [][2]string
}

func NewCollector(o ConnectOpts) *Collector { return &Collector{opts: o} }

func (c *Collector) User() string         { return c.opts.User }
func (c *Collector) SetPassword(p string) { c.opts.Password = &p }

func (c *Collector) Close() {
	if c.conn != nil {
		closeConn(c.conn)
		c.conn = nil
	}
}

func (c *Collector) connect(ctx context.Context) error {
	if c.conn != nil {
		return nil
	}
	conn, err := openConn(ctx, c.opts)
	if err != nil {
		return fmt.Errorf("cannot connect: %w", err)
	}
	rows, err := query(ctx, conn, "SELECT current_setting('server_version_num')::int AS v")
	if err == nil && len(rows) == 0 {
		err = errors.New("no result")
	}
	if err != nil {
		closeConn(conn)
		return fmt.Errorf("cannot query server version: %w", err)
	}
	if c.version = int(rows[0].Num("v")); c.version < minVersion {
		closeConn(conn)
		return fmt.Errorf("PostgreSQL 10 or newer is required (server_version_num %d)", c.version)
	}
	c.conn = conn
	return nil
}

// collectError는 원래 오류를 유지하면서 메시지를 한 줄로 정리한다.
type collectError struct{ err error }

func (e collectError) Error() string { return shortErr(e.err) }
func (e collectError) Unwrap() error { return e.err }

func (c *Collector) run(ctx context.Context, sql func() string) ([]*grid.Doc, error) {
	if err := c.connect(ctx); err != nil {
		return nil, collectError{err}
	}
	rows, err := query(ctx, c.conn, sql())
	if err != nil {
		// 권한·구문 오류(42xxx), 타임아웃(57014) 등 일반 SQL 오류는 연결을 유지한다.
		// 그 밖(연결 끊김 등)은 다음 수집 때 새로 접속한다.
		st := sqlState(err)
		if c.conn.IsClosed() || st == "" || strings.HasPrefix(st, "08") || strings.HasPrefix(st, "57P") {
			c.Close()
		}
	}
	return rows, err
}

func (c *Collector) query(ctx context.Context, what string, sql func() string) ([]*grid.Doc, error) {
	if c.replay != nil {
		return c.replay(what)
	}
	rows, err := c.run(ctx, sql)
	var ce collectError
	if err != nil && !errors.As(err, &ce) {
		err = collectError{fmt.Errorf("%s failed: %w", what, err)}
	}
	return rows, err
}

func text(s string) func() string { return func() string { return s } }

func (c *Collector) serverStatus(ctx context.Context) (*grid.Doc, error) {
	rows, err := c.query(ctx, "status query", func() string { return statusSQL(c.version) })
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errors.New("status query failed: no rows")
	}
	return rows[0], nil
}

func (c *Collector) Ping(ctx context.Context) error {
	_, err := c.serverStatus(ctx)
	return err
}

// WantsPassword: 비밀번호 없이 접속했는데 서버가 인증을 거부한 경우.
func (c *Collector) WantsPassword(err error) bool {
	return c.opts.Password == nil && (sqlState(err) == "28P01" ||
		strings.Contains(err.Error(), "no password supplied") ||
		strings.Contains(err.Error(), "password authentication failed"))
}

func (c *Collector) Collect(ctx context.Context, mode byte, showIdle bool) (core.Snapshot, error) {
	status, err := c.serverStatus(ctx)
	if err != nil {
		return nil, err
	}
	s := &Snapshot{mode: mode, status: status}
	var rows []*grid.Doc
	switch mode {
	case Queries:
		where := pick(showIdle, whereAll, whereActive)
		rows, err = c.query(ctx, "sessions query", text(sessionsSQL(where, false)))
		s.sessions, s.hasSession = grid.MapRows(rows, newSession), true
	case Locks:
		rows, err = c.query(ctx, "sessions query", text(sessionsSQL(sql("sessions_where_blocking"), true)))
		s.sessions, s.hasSession = grid.MapRows(rows, newSession), true
	case Transactions:
		rows, err = c.query(ctx, "transactions query", text(sql("txns")))
		s.hasTxns = true
		for _, t := range grid.MapRows(rows, newTxn) {
			if t.App != AppName {
				s.txns = append(s.txns, t)
			}
		}
	case Replication:
		s.repl = c.replStatus(ctx, status.Bool("in_recovery"))
	case IO:
		rows, err = c.query(ctx, "table stats query", text(sql("tables")))
		s.tables, s.hasTables = grid.MapRows(rows, newTable), true
	case Statements:
		if time.Since(c.statementsAt) >= statementsMinInterval {
			s.queries, s.queriesErr = c.statements(ctx)
			s.hasQueries = s.queriesErr == ""
			c.statementsAt = time.Now()
		}
	case Databases:
		s.dbs, err = c.databases(ctx)
	case Vacuum:
		rows, err = c.query(ctx, "vacuum query", text(sql("vacuum")))
		s.vacuum, s.hasVacuum = grid.MapRows(rows, newVacTable), true
	case Buffers:
		s.settings, err = c.serverSettings(ctx)
	}
	if err != nil {
		return nil, err
	}
	s.taken = time.Now()
	return s, nil
}

func (c *Collector) replStatus(ctx context.Context, standby bool) *ReplStatus {
	out := &ReplStatus{Role: pick(standby, "standby", "primary")}
	add := func(kind, what string, sql func() string) {
		if out.Err != "" {
			return
		}
		rows, err := c.query(ctx, what, sql)
		if err != nil {
			out.Err = err.Error()
			return
		}
		for _, r := range rows {
			out.Rows = append(out.Rows, newReplRow(kind, r))
		}
	}
	if standby {
		add("receiver", "wal receiver query", func() string { return receiverSQL(c.version) })
	}
	add("replica", "pg_stat_replication query", text(sql("repl_replicas")))
	add("slot", "replication slots query", func() string { return slotsSQL(c.version) })
	return out
}

func (c *Collector) statements(ctx context.Context) ([]QueryRaw, string) {
	if time.Since(c.pgssAt) >= pgssCache {
		rows, err := c.query(ctx, "pg_extension query", text(sql("pgss_schema")))
		if err != nil {
			return nil, err.Error()
		}
		c.pgssSchema, c.pgssAt = "", time.Now()
		if len(rows) > 0 {
			c.pgssSchema = rows[0].Str("nspname")
		}
	}
	if c.pgssSchema == "" {
		db := c.opts.DBName
		if db == "" {
			db = "postgres"
		}
		return nil, fmt.Sprintf("pg_stat_statements is not installed in database '%s' "+
			"(shared_preload_libraries = 'pg_stat_statements', then CREATE EXTENSION pg_stat_statements)", db)
	}
	rows, err := c.query(ctx, "pg_stat_statements query", func() string { return statementsSQL(c.version, c.pgssSchema) })
	if err != nil {
		c.pgssAt = time.Time{} // 확장이 제거됐을 수도 있다
		return nil, err.Error()
	}
	return grid.MapRows(rows, newQuery), ""
}

// databases의 통계는 매번, 크기(pg_database_size: 디렉터리를 훑는다)는 10초 캐시한다.
func (c *Collector) databases(ctx context.Context) ([]DBRaw, error) {
	rows, err := c.query(ctx, "databases query", text(sql("databases")))
	if err != nil {
		return nil, err
	}
	if time.Since(c.sizesAt) >= dbSizesCache {
		c.sizes = map[int64]any{}
		sizes, _ := c.query(ctx, "database size query", text(sql("database_sizes"))) // 실패하면 크기만 비운다
		for _, r := range sizes {
			c.sizes[int64(r.Num("oid"))] = r.Get("size")
		}
		c.sizesAt = time.Now()
	}
	for _, r := range rows {
		r.Set("size", c.sizes[int64(r.Num("oid"))])
	}
	return grid.MapRows(rows, newDB), nil
}

func (c *Collector) serverSettings(ctx context.Context) ([][2]string, error) {
	if c.settings != nil && time.Since(c.settingsAt) < settingsCache {
		return c.settings, nil
	}
	rows, err := c.query(ctx, "settings query", text(settingsSQL()))
	if err != nil {
		return nil, err
	}
	got := map[string]string{}
	for _, r := range rows {
		got[r.Str("name")] = r.Str("value")
	}
	out := [][2]string{}
	for _, n := range settingNames {
		if v, ok := got[n]; ok {
			out = append(out, [2]string{n, v})
		}
	}
	c.settings, c.settingsAt = out, time.Now()
	return out, nil
}

// replicas는 이 서버에 스트리밍 복제로 붙어 있는 스탠바이의 주소다.
func (c *Collector) replicas(ctx context.Context) ([]string, error) {
	rows, err := c.query(ctx, "pg_stat_replication query", text(sql("replicas")))
	var out []string
	for _, r := range rows {
		if a := r.Str("addr"); a != "" {
			out = append(out, a)
		}
	}
	return out, err
}

func (c *Collector) Kill(ctx context.Context, t grid.KillTarget) (string, error) {
	if t.ID <= 0 {
		return "", fmt.Errorf("invalid pid %d", t.ID)
	}
	fn := pick(t.Action == "cancel", "pg_cancel_backend", "pg_terminate_backend")
	rows, err := c.run(ctx, text(fmt.Sprintf("SELECT %s(%d) AS ok", fn, t.ID)))
	switch {
	case err != nil:
		return "", collectError{err}
	case len(rows) == 0 || !rows[0].Bool("ok"):
		return fmt.Sprintf("%s(%d): no such backend (already gone?)", fn, t.ID), nil
	case t.Action == "cancel":
		return fmt.Sprintf("query of pid %d cancelled", t.ID), nil
	case t.What == "transaction":
		return fmt.Sprintf("pid %d terminated (its transaction is rolled back)", t.ID), nil
	}
	return fmt.Sprintf("pid %d terminated", t.ID), nil
}
