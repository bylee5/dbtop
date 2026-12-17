// 오래된 SQL Server가 스스로 만든 인증서에는 일련번호가 음수인 것이 있다.
//
//go:debug x509negativeserial=1
package main

import (
	"os"

	"dbtop/internal/mssql"
)

func main() { os.Exit(mssql.Main(os.Args[1:])) }
