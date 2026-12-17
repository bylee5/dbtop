package oracle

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
	queriesMinInterval = 5 * time.Second // 커서 캐시는 크므로 최소 5초 간격으로만 조회한다
	spacesCache        = 30 * time.Second
	textBatch          = 20   // sqltext.sql의 바인드 변수 수
	textCacheSize      = 2000 // 기억해 둘 SQL 문장 수
)

// Collector는 서버 하나에 대한 연결과 수집이다. 한 번에 한 고루틴만 사용한다.
// 연결이 끊기면 다음 수집 때 다시 접속한다.
type Collector struct {
	opts   ConnectOpts
	conn   *conn
	replay func(what string) ([]*grid.Doc, error) // 테스트용: 서버 대신 쓴다

	queriesAt time.Time
	spacesAt  time.Time
	spaces    []Space
	texts     map[string]string   // SQL_ID → 전체 문장
	objects   map[[2]int64]string // (CON_ID, OBJECT_ID) → 이름
}

func NewCollector(o ConnectOpts) *Collector {
	return &Collector{opts: o, texts: map[string]string{}, objects: map[[2]int64]string{}}
}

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

func (c *Collector) query(ctx context.Context, what, sql string, args ...any) ([]*grid.Doc, error) {
	if c.replay != nil {
		return c.replay(what)
	}
	if err := c.connect(ctx); err != nil {
		return nil, err
	}
	rows, err := c.conn.query(ctx, sql, args...)
	if err != nil {
		// 권한·구문 오류 등은 연결을 유지하고, 그 밖에는 다음에 새로 접속한다.
		if connectionLost(err) {
			c.Close()
		}
		return nil, collectError{what + " failed", err}
	}
	return rows, nil
}

func (c *Collector) serverStatus(ctx context.Context) (*grid.Doc, error) {
	server, err := c.query(ctx, "server query", sql("server"))
	if err != nil {
		return nil, err
	}
	if len(server) == 0 {
		return nil, errors.New("server query failed: no rows")
	}
	metrics, err := c.query(ctx, "metrics query", sql("metrics"))
	if err != nil {
		return nil, err
	}
	waits, err := c.query(ctx, "wait events query", sql("waits"))
	if err != nil {
		return nil, err
	}
	return parseStatus(server[0], metrics, waits), nil
}

func (c *Collector) Ping(ctx context.Context) error {
	_, err := c.query(ctx, "server query", sql("server"))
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
	case Queries, Locks:
		s.sessions, err = c.sessions(ctx, mode, showIdle)
		s.hasSession = true
	case Transactions:
		rows, err = c.query(ctx, "transactions query", sql("txns"))
		s.txns, s.hasTxns = grid.MapRows(rows, newTxn), true
		c.addTexts(ctx, rows)
		for i := range s.txns {
			s.txns[i].Text = statement(rows[i].Str("sql_text"))
		}
	case Replication, Overview:
		s.repl = c.replStatus(ctx, status)
	case IO:
		rows, err = c.query(ctx, "file stats query", sql("files"))
		s.files, s.hasFiles = grid.MapRows(rows, newFile), true
	case TopSQL:
		if time.Since(c.queriesAt) >= queriesMinInterval {
			rows, err = c.query(ctx, "SQL stats query", sql("queries"))
			s.queries, s.hasQueries = grid.MapRows(rows, newSQL), true
			c.queriesAt = time.Now()
		}
	case Tablespaces:
		s.spaces, err = c.tablespaces(ctx)
		s.hasSpaces = true
	case Buffers:
		s.memory, err = c.memory(ctx)
	}
	if err == nil && c.conn == nil && c.replay == nil { // 무시한 오류였지만 연결이 끊겼다
		err = errors.New("connection lost")
	}
	if err != nil {
		return nil, err
	}
	s.taken = time.Now()
	return s, nil
}

func (c *Collector) sessions(ctx context.Context, mode byte, showIdle bool) ([]Session, error) {
	rows, err := c.query(ctx, "sessions query", sessionsSQL(mode, showIdle))
	if err != nil {
		return nil, err
	}
	c.addTexts(ctx, rows)
	out := grid.MapRows(rows, newSession)
	for i := range out {
		s := &out[i]
		s.Text = statement(rows[i].Str("sql_text"))
		if mode == Locks && s.ObjectID > 0 {
			if s.Object = c.object(ctx, s.ConID, s.ObjectID); s.Object != "" {
				rows[i].Set("wait_object", s.Object)
			}
		}
	}
	return out, nil
}

// addTexts는 행마다 SQL_ID의 전체 문장을 붙인다. 문장은 바뀌지 않으므로 처음 보는 것만 서버에서 읽는다.
// v$sqlstats에는 첫 실행이 끝날 때까지 앞부분만 있으므로 v$sql에서 읽는다. 커서 캐시에서 밀려났거나 조회에 실패하면 비워 둔다.
func (c *Collector) addTexts(ctx context.Context, rows []*grid.Doc) {
	id := func(r *grid.Doc) string {
		if v := r.Str("sql_id"); v != "" {
			return v
		}
		return r.Str("prev_sql_id")
	}
	var missing []any
	seen := map[string]bool{"": true}
	for _, r := range rows {
		k := id(r)
		if _, ok := c.texts[k]; !ok && !seen[k] {
			missing = append(missing, k)
		}
		seen[k] = true
	}
	if len(c.texts)+len(missing) > textCacheSize {
		c.texts = map[string]string{}
		missing = nil
		for k := range seen {
			if k != "" {
				missing = append(missing, k)
			}
		}
	}
	for len(missing) > 0 {
		args := make([]any, textBatch) // 남는 자리는 NULL: 문장 하나를 계속 재사용한다
		n := copy(args, missing)
		missing = missing[n:]
		for i := n; i < textBatch; i++ {
			args[i] = ""
		}
		texts, err := c.query(ctx, "SQL text query", sql("sqltext"), args...)
		if err != nil {
			break
		}
		for _, t := range texts {
			c.texts[t.Str("sql_id")] = strings.TrimRight(t.Str("sql_fulltext"), "\x00 \n")
		}
	}
	for _, r := range rows {
		if text := c.texts[id(r)]; text != "" {
			r.Set("sql_text", text)
		}
	}
}

// object는 락 대기 대상의 이름이다. 권한이 없거나 조회에 실패하면 번호를 쓴다.
func (c *Collector) object(ctx context.Context, con, id int64) string {
	key := [2]int64{con, id}
	if name, ok := c.objects[key]; ok {
		return name
	}
	name := fmt.Sprintf("object %d", id)
	// CON_ID 0은 비CDB, 현재 컨테이너 안이면 DBA_OBJECTS로 충분하다.
	rows, err := c.query(ctx, "object query", sql("object", "objects", "cdb_objects")+" AND con_id = :2", id, con)
	if err == nil && len(rows) == 0 {
		rows, err = c.query(ctx, "object query", sql("object", "objects", "dba_objects"), id)
	}
	if err == nil && len(rows) > 0 {
		name = rows[0].Str("name")
	}
	if err == nil || !connectionLost(err) {
		c.objects[key] = name
	}
	return name
}

func (c *Collector) replStatus(ctx context.Context, status *grid.Doc) *ReplStatus {
	g := newGauges(status)
	if g.isStandby() {
		stats, err := c.query(ctx, "Data Guard stats query", sql("dgstats"))
		if err != nil {
			return &ReplStatus{Err: err.Error()}
		}
		procs, _ := c.query(ctx, "Data Guard process query", sql("dgprocess")) // 없어도 지연은 보여 준다
		rows, lag := standbyRows(g.name, stats, procs)
		return &ReplStatus{Rows: rows, Lag: lag}
	}
	rows, err := c.query(ctx, "archive destinations query", sql("dests"))
	if err != nil {
		return &ReplStatus{Err: err.Error()}
	}
	if len(rows) == 0 {
		return &ReplStatus{Err: "Data Guard is not configured (no remote archive destination)"}
	}
	return &ReplStatus{Rows: destRows(rows)}
}

// tablespaces: 크기 조회는 파일 수에 따라 비용이 있으므로 30초 캐시한다.
func (c *Collector) tablespaces(ctx context.Context) ([]Space, error) {
	if c.spaces != nil && time.Since(c.spacesAt) < spacesCache {
		return c.spaces, nil
	}
	rows, err := c.query(ctx, "tablespaces query", sql("tablespaces"))
	if err != nil {
		return nil, err
	}
	// TEMP의 사용량 뷰는 할당된 익스텐트를 모두 쓴 것으로 센다. 실제 사용량으로 바꾼다.
	temp := map[string]*grid.Doc{}
	usage, _ := c.query(ctx, "temp usage query", sql("tempuse"))
	for _, r := range usage {
		temp[r.Str("pdb")+"/"+r.Str("tablespace_name")] = r
	}
	for _, r := range rows {
		if u := temp[r.Str("pdb")+"/"+r.Str("tablespace_name")]; u != nil {
			r.Set("used_bytes", u.Get("used_bytes"))
			r.Set("temp_users", u.Get("users"))
		} else if r.Str("contents") == "TEMPORARY" {
			r.Set("used_bytes", int64(0))
		}
	}
	spaces := grid.MapRows(rows, newSpace)
	fra, _ := c.query(ctx, "recovery area query", sql("fra"))
	spaces = append(spaces, grid.MapRows(fra, newFRA)...)
	c.spaces, c.spacesAt = spaces, time.Now()
	return spaces, nil
}

func (c *Collector) memory(ctx context.Context) (*memory, error) {
	m := &memory{undo: grid.NewDoc()}
	var err error
	if m.sgastat, err = c.query(ctx, "SGA query", sql("sgastat")); err != nil {
		return nil, err
	}
	if m.redo, err = c.query(ctx, "redo log query", sql("redo")); err != nil {
		return nil, err
	}
	undo, err := c.query(ctx, "undo query", sql("undo"))
	if err == nil && len(undo) > 0 {
		m.undo = undo[0]
	}
	return m, err
}

// instances는 이 데이터베이스의 (RAC) 인스턴스 이름이다.
func (c *Collector) instances(ctx context.Context) ([]string, error) {
	rows, err := c.query(ctx, "instances query", sql("instances"))
	var out []string
	for _, r := range rows {
		out = append(out, r.Str("instance_name"))
	}
	return out, err
}

// killData는 KillTarget.Data에 들어간다. SID는 재사용되므로 SERIAL#까지 같아야 종료된다.
type killData struct{ serial, inst int64 }

const actionCancel = "cancel"

func killSQL(t grid.KillTarget) (string, error) {
	d, _ := t.Data.(killData)
	if t.ID <= 0 || d.serial <= 0 {
		return "", fmt.Errorf("invalid session %d,%d", t.ID, d.serial)
	}
	who := fmt.Sprintf("%d,%d", t.ID, d.serial)
	if d.inst > 0 {
		who += fmt.Sprintf(",@%d", d.inst)
	}
	if t.Action == actionCancel {
		return "ALTER SYSTEM CANCEL SQL '" + who + "'", nil
	}
	return "ALTER SYSTEM KILL SESSION '" + who + "' IMMEDIATE", nil
}

func (c *Collector) Kill(ctx context.Context, t grid.KillTarget) (string, error) {
	text, err := killSQL(t)
	if err != nil {
		return "", err
	}
	if err := c.connect(ctx); err != nil {
		return "", err
	}
	_, err = c.conn.query(ctx, text)
	if err != nil && connectionLost(err) {
		c.Close()
	}
	what := "killed"
	if t.Action == actionCancel {
		what = "SQL cancelled"
	}
	switch {
	case errorCode(err) == 31: // ORA-00031: 롤백이 끝나는 대로 종료된다
		return fmt.Sprintf("session %d is marked for kill (rolling back)", t.ID), nil
	case err != nil:
		return "", errors.New(shortErr(err))
	}
	return fmt.Sprintf("session %d: %s%s", t.ID, what,
		grid.When(t.What == "transaction" && t.Action != actionCancel, " (its transaction is rolled back)")), nil
}
