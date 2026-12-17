// Package sqlconn은 database/sql 드라이버로 연결 하나를 잡고 쓰는 공통 코드다.
package sqlconn

import (
	"context"
	"database/sql"
	"database/sql/driver"

	"dbtop/internal/grid"
)

// Conn은 서버와의 연결 하나다.
type Conn struct {
	db     *sql.DB
	c      *sql.Conn
	decode func(typ string, v any) any // 드라이버가 준 값 → 화면 코드가 다루는 타입
}

// Open은 ctx가 끝나면 드라이버가 아직 로그인 중이어도 바로 돌아온다.
func Open(ctx context.Context, connector driver.Connector, decode func(typ string, v any) any) (*Conn, error) {
	type result struct {
		c   *Conn
		err error
	}
	ch := make(chan result, 1)
	go func() {
		db := sql.OpenDB(connector)
		c, err := db.Conn(ctx)
		if err != nil {
			db.Close()
			ch <- result{err: err}
			return
		}
		ch <- result{c: &Conn{db, c, decode}}
	}()
	select {
	case r := <-ch:
		return r.c, r.err
	case <-ctx.Done():
		go func() { // 늦게라도 붙으면 닫는다
			if r := <-ch; r.c != nil {
				r.c.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

func (c *Conn) Close() {
	c.c.Close()
	c.db.Close()
}

// Query는 문장(배치)을 실행해 결과 집합을 모두 읽는다.
func (c *Conn) Query(ctx context.Context, text string, args ...any) ([][]*grid.Doc, error) {
	rows, err := c.c.QueryContext(ctx, text, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sets [][]*grid.Doc
	for more := true; more; more = rows.NextResultSet() {
		types, err := rows.ColumnTypes()
		if err != nil {
			return nil, err
		}
		if len(types) == 0 { // SELECT가 아닌 문장
			continue
		}
		set := []*grid.Doc{}
		vals, ptrs := make([]any, len(types)), make([]any, len(types))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		for rows.Next() {
			if err := rows.Scan(ptrs...); err != nil {
				return nil, err
			}
			d := grid.NewDoc()
			for i, t := range types {
				d.Set(t.Name(), c.decode(t.DatabaseTypeName(), vals[i]))
			}
			set = append(set, d)
		}
		sets = append(sets, set)
	}
	return sets, rows.Err()
}
