/* mssqltop */
SELECT s.session_id, r.request_id, r.status AS req_status, s.status AS sess_status, r.command,
       DB_NAME(COALESCE(r.database_id, s.database_id)) AS db, s.login_name, s.host_name,
       s.program_name, c.client_net_address, r.start_time, r.total_elapsed_time AS elapsed_ms,
       r.cpu_time AS req_cpu_time, r.logical_reads AS req_logical_reads, r.reads AS req_reads,
       r.writes AS req_writes, r.row_count, s.cpu_time AS sess_cpu_time,
       s.logical_reads AS sess_logical_reads, s.writes AS sess_writes,
       r.wait_type, r.wait_time, r.last_wait_type, r.wait_resource, r.blocking_session_id,
       r.percent_complete, r.granted_query_memory * 8 AS granted_kb,
       COALESCE(r.open_transaction_count, s.open_transaction_count) AS open_tran,
       COALESCE(r.transaction_isolation_level, s.transaction_isolation_level) AS isolation,
       s.is_user_process, s.login_time, s.last_request_start_time, s.last_request_end_time,
       SYSDATETIME() AS now, {lock_cols},
       OBJECT_SCHEMA_NAME(t.objectid, t.dbid) + N'.' + OBJECT_NAME(t.objectid, t.dbid) AS object_name,
       CASE WHEN r.request_id IS NULL OR r.statement_start_offset IS NULL THEN t.text
            ELSE SUBSTRING(t.text, r.statement_start_offset / 2 + 1,
                 (CASE WHEN r.statement_end_offset = -1 THEN DATALENGTH(t.text)
                       ELSE r.statement_end_offset END - r.statement_start_offset) / 2 + 1)
       END AS statement,
       t.text AS batch_text
FROM sys.dm_exec_sessions AS s
LEFT JOIN sys.dm_exec_requests AS r ON r.session_id = s.session_id
OUTER APPLY (SELECT TOP (1) cn.client_net_address, cn.most_recent_sql_handle
             FROM sys.dm_exec_connections AS cn WHERE cn.session_id = s.session_id) AS c
OUTER APPLY sys.dm_exec_sql_text(COALESCE(r.sql_handle, c.most_recent_sql_handle)) AS t
{lock_join}
WHERE s.session_id <> @@SPID AND ({where})
