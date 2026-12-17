package mssql

// 성능 카운터의 짧은 이름 → "개체/카운터" (개체 이름의 "SQLServer:" 접두사 제외).
// 인스턴스가 있는 카운터는 "_Total" 인스턴스를 쓴다.

// rateCounters는 누적값이라 두 표본의 차이로 초당 값을 만든다.
var rateCounters = map[string]string{
	"batch":            "SQL Statistics/Batch Requests/sec",
	"compiles":         "SQL Statistics/SQL Compilations/sec",
	"recompiles":       "SQL Statistics/SQL Re-Compilations/sec",
	"attention":        "SQL Statistics/SQL Attention rate",
	"trans":            "Databases/Transactions/sec",
	"write_trans":      "Databases/Write Transactions/sec",
	"log_flushes":      "Databases/Log Flushes/sec",
	"log_bytes":        "Databases/Log Bytes Flushed/sec",
	"logins":           "General Statistics/Logins/sec",
	"logouts":          "General Statistics/Logouts/sec",
	"lock_requests":    "Locks/Lock Requests/sec",
	"lock_waits":       "Locks/Lock Waits/sec",
	"lock_timeouts":    "Locks/Lock Timeouts/sec",
	"deadlocks":        "Locks/Number of Deadlocks/sec",
	"page_reads":       "Buffer Manager/Page reads/sec",
	"page_writes":      "Buffer Manager/Page writes/sec",
	"page_lookups":     "Buffer Manager/Page lookups/sec",
	"lazy_writes":      "Buffer Manager/Lazy writes/sec",
	"checkpoint_pages": "Buffer Manager/Checkpoint pages/sec",
	"readahead_pages":  "Buffer Manager/Readahead pages/sec",
	"full_scans":       "Access Methods/Full Scans/sec",
	"index_searches":   "Access Methods/Index Searches/sec",
	"page_splits":      "Access Methods/Page Splits/sec",
	"forwarded":        "Access Methods/Forwarded Records/sec",
	"worktables":       "Access Methods/Worktables Created/sec",
	"errors":           "SQL Errors/Errors/sec",
}

// gaugeCounters는 그 시점의 값이다.
var gaugeCounters = map[string]string{
	"user_connections":   "General Statistics/User Connections",
	"processes_blocked":  "General Statistics/Processes blocked",
	"ple":                "Buffer Manager/Page life expectancy",
	"db_pages":           "Buffer Manager/Database pages",
	"target_pages":       "Buffer Manager/Target pages",
	"hit_ratio":          "Buffer Manager/Buffer cache hit ratio",
	"hit_ratio_base":     "Buffer Manager/Buffer cache hit ratio base",
	"total_server_kb":    "Memory Manager/Total Server Memory (KB)",
	"target_server_kb":   "Memory Manager/Target Server Memory (KB)",
	"stolen_kb":          "Memory Manager/Stolen Server Memory (KB)",
	"free_kb":            "Memory Manager/Free Memory (KB)",
	"grants_pending":     "Memory Manager/Memory Grants Pending",
	"grants_outstanding": "Memory Manager/Memory Grants Outstanding",
	"workspace_kb":       "Memory Manager/Granted Workspace Memory (KB)",
	"plan_cache_pages":   "Plan Cache/Cache Pages",
	"tempdb_free_kb":     "Transactions/Free Space in tempdb (KB)",
	"version_store_kb":   "Transactions/Version Store Size (KB)",
	"longest_txn_secs":   "Transactions/Longest Transaction Running Time",
	"active_temp_tables": "General Statistics/Active Temp Tables",
}
