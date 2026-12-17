// postgresqltop은 innotop 스타일의 PostgreSQL 실시간 모니터다.
package main

import (
	"os"

	"dbtop/internal/pg"
)

func main() { os.Exit(pg.Main(os.Args[1:])) }
