package mssql

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dbtop/internal/core"
	"dbtop/internal/grid"
)

const (
	queriesMinInterval = 5 * time.Second // 플랜 캐시는 크므로 최소 5초 간격으로만 조회한다
	dbsCache           = 10 * time.Second
	backupsCache       = time.Minute
)

// Collector는 서버 하나에 대한 연결과 수집이다. 한 번에 한 고루틴만 사용한다.
// 연결이 끊기면 다음 수집 때 다시 접속한다.
type Collector struct {
	opts   ConnectOpts
	conn   *conn
	replay func(what string) ([][]*grid.Doc, error) // 테스트용: 서버 대신 쓴다

	queriesAt time.Time
	dbsAt     time.Time
	dbs       []DBInfo
	backupsAt time.Time
	backups   map[string]*grid.Doc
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

func (c *Collector) sets(ctx context.Context, what, sql string) ([][]*grid.Doc, error) {
	if c.replay != nil {
		return c.replay(what)
	}
	if err := c.connect(ctx); err != nil {
		return nil, err
	}
	sets, err := c.conn.query(ctx, sql)
	if err != nil {
		// 권한·구문 오류 등은 연결을 유지하고, 그 밖에는 다음에 새로 접속한다.
		if connectionLost(err) {
			c.Close()
		}
		return nil, collectError{what + " failed", err}
	}
	return sets, nil
}

func (c *Collector) query(ctx context.Context, what, sql string) ([]*grid.Doc, error) {
	sets, err := c.sets(ctx, what, sql)
	if err != nil || len(sets) == 0 {
		return nil, err
	}
	return sets[0], nil
}

func (c *Collector) serverStatus(ctx context.Context) (*grid.Doc, error) {
	sets, err := c.sets(ctx, "status query", statusSQL)
	if err != nil {
		return nil, err
	}
	if len(sets) == 0 || len(sets[0]) == 0 {
		return nil, errors.New("status query failed: no rows")
	}
	return parseStatus(sets), nil
}

// parseStatus는 status.sql의 결과 집합들을 상태 샘플 하나로 모은다.
func parseStatus(sets [][]*grid.Doc) *grid.Doc {
	set := func(i int) []*grid.Doc {
		if i < len(sets) {
			return sets[i]
		}
		return nil
	}
	one := func(i int) *grid.Doc {
		if rows := set(i); len(rows) > 0 {
			return rows[0]
		}
		return grid.NewDoc()
	}
	s, counters, waits := one(0), grid.NewDoc(), grid.NewDoc()
	for _, r := range set(1) {
		object := r.Str("o") // "SQLServer:Databases" 또는 "MSSQL$INST:Databases"
		_, after, ok := strings.Cut(object, ":")
		if ok {
			object = after
		}
		counters.Set(object+"/"+r.Str("c"), r.Get("v"))
	}
	for _, r := range set(7) {
		waits.Set(r.Str("wait_type"), waitStat{r.Num("waiting_tasks_count"), r.Num("wait_time_ms"), r.Num("signal_wait_time_ms")})
	}
	s.Set("counters", counters)
	s.Set("sessions", one(2))
	s.Set("io", one(3))
	s.Set("mem", one(4))
	s.Set("cpu", one(5))
	s.Set("role", one(6).Str("role"))
	s.Set("ag", one(6).Str("ag"))
	s.Set("waits", waits)
	return s
}

func (c *Collector) Ping(ctx context.Context) error {
	_, err := c.serverStatus(ctx)
	return err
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
		where := whereActive
		if showIdle {
			where = whereAll
		}
		s.sessions, err = c.sessions(ctx, where, false)
		s.hasSession = true
	case Locks:
		s.sessions, err = c.sessions(ctx, sql("sessions_where_blocking"), true)
		s.hasSession = true
	case Transactions:
		rows, err = c.query(ctx, "transactions query", sql("txns"))
		s.hasTxns = true
		for _, t := range grid.MapRows(rows, newTxn) {
			if t.Program != AppName {
				s.txns = append(s.txns, t)
			}
		}
	case Replication, Overview:
		s.repl = c.replStatus(ctx, status)
	case IO:
		rows, err = c.query(ctx, "file stats query", sql("files"))
		s.files, s.hasFiles = grid.MapRows(rows, newFile), true
	case PlanCache:
		if time.Since(c.queriesAt) >= queriesMinInterval {
			rows, err = c.query(ctx, "query stats", sql("queries"))
			s.queries, s.hasQueries = grid.MapRows(rows, newQuery), true
			c.queriesAt = time.Now()
		}
	case Databases:
		s.dbs, err = c.databases(ctx)
		s.hasDBs = true
	case Buffers:
		s.clerks, err = c.query(ctx, "memory clerks", sql("clerks"))
		s.hasClerks = true
	}
	if err != nil {
		return nil, err
	}
	s.taken = time.Now()
	return s, nil
}

// sessions는 innotop이 자기 자신을 숨기듯 모니터링 연결을 뺀다.
func (c *Collector) sessions(ctx context.Context, where string, locks bool) ([]Session, error) {
	rows, err := c.query(ctx, "sessions query", sessionsSQL(where, locks))
	var out []Session
	for _, s := range grid.MapRows(rows, newSession) {
		if s.Program != AppName {
			out = append(out, s)
		}
	}
	return out, err
}

func (c *Collector) replStatus(ctx context.Context, status *grid.Doc) *ReplStatus {
	if status.Num("hadr") == 0 {
		return &ReplStatus{Err: "Always On availability groups are not enabled on this instance"}
	}
	rows, err := c.query(ctx, "availability group query", sql("repl"))
	if err != nil {
		return &ReplStatus{Err: err.Error()}
	}
	if len(rows) == 0 {
		return &ReplStatus{Err: "Always On is enabled but this instance is not in an availability group"}
	}
	return newReplStatus(rows)
}

// databases: 크기 조회는 비용이 있으므로 10초, 백업 이력은 60초 캐시한다.
func (c *Collector) databases(ctx context.Context) ([]DBInfo, error) {
	if c.dbs != nil && time.Since(c.dbsAt) < dbsCache {
		return c.dbs, nil
	}
	rows, err := c.query(ctx, "databases query", sql("databases"))
	if err != nil {
		return nil, err
	}
	// 로그 사용률: 권한이 없으면 비워 둔다. 컬럼은 이름, 크기(MB), 사용률(%), 상태 순이다.
	used := map[string]any{}
	space, _ := c.query(ctx, "DBCC SQLPERF", "DBCC SQLPERF(LOGSPACE) WITH NO_INFOMSGS")
	for _, r := range space {
		if k := r.Keys(); len(k) >= 3 {
			used[r.Str(k[0])] = r.Num(k[2])
		}
	}
	if c.backups == nil || time.Since(c.backupsAt) >= backupsCache {
		c.backups, c.backupsAt = map[string]*grid.Doc{}, time.Now()
		history, _ := c.query(ctx, "backup history", sql("backups")) // msdb 권한이 없으면 비운다
		for _, r := range history {
			c.backups[r.Str("database_name")] = r
		}
	}
	for _, r := range rows {
		name := r.Str("name")
		r.Set("log_used_pct", used[name])
		for _, k := range []string{"last_full", "last_diff", "last_log"} {
			r.Set(k, c.backups[name].Get(k))
		}
	}
	c.dbs, c.dbsAt = grid.MapRows(rows, newDB), time.Now()
	return c.dbs, nil
}

// replicas는 이 인스턴스가 속한 가용성 그룹의 복제본 서버 이름이다.
func (c *Collector) replicas(ctx context.Context) ([]string, error) {
	rows, err := c.query(ctx, "availability replicas query", sql("replicas"))
	var out []string
	for _, r := range rows {
		if n := r.Str("replica_server_name"); n != "" {
			out = append(out, n)
		}
	}
	return out, err
}

func (c *Collector) Kill(ctx context.Context, t grid.KillTarget) (string, error) {
	if t.ID <= 0 {
		return "", fmt.Errorf("invalid session id %d", t.ID)
	}
	if err := c.connect(ctx); err != nil {
		return "", err
	}
	if _, err := c.conn.query(ctx, fmt.Sprintf("KILL %d", t.ID)); err != nil {
		if connectionLost(err) {
			c.Close()
		}
		return "", errors.New(shortErr(err))
	}
	return fmt.Sprintf("KILL %d sent%s", t.ID, grid.When(t.What == "transaction", " (its transaction will be rolled back)")), nil
}
