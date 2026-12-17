package main

import (
	"os"

	"dbtop/internal/mongo"
)

func main() { os.Exit(mongo.Main(os.Args[1:])) }
