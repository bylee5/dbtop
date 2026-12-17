package main

import (
	"os"

	"dbtop/internal/oracle"
)

func main() { os.Exit(oracle.Main(os.Args[1:])) }
