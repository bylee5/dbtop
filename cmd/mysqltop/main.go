package main

import (
	"os"

	"dbtop/internal/mysql"
)

func main() { os.Exit(mysql.Main(os.Args[1:])) }
