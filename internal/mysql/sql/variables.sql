SHOW GLOBAL VARIABLES WHERE Variable_name IN (
  'hostname', 'port', 'version', 'version_comment', 'server_id', 'server_uuid', 'read_only',
  'super_read_only', 'max_connections', 'max_user_connections', 'innodb_buffer_pool_size',
  'innodb_buffer_pool_instances', 'innodb_page_size', 'innodb_log_file_size',
  'innodb_log_files_in_group', 'innodb_redo_log_capacity', 'innodb_flush_log_at_trx_commit',
  'innodb_io_capacity', 'innodb_flush_method', 'sync_binlog', 'log_bin', 'binlog_format',
  'gtid_mode', 'gtid_strict_mode', 'transaction_isolation', 'tx_isolation', 'table_open_cache',
  'open_files_limit', 'thread_cache_size', 'performance_schema', 'long_query_time',
  'slow_query_log', 'innodb_lock_wait_timeout', 'lock_wait_timeout', 'wait_timeout',
  'max_execution_time', 'aurora_version', 'wsrep_on')
