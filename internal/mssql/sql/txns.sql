/* mssqltop */
SELECT st.session_id, at.transaction_id, at.name, at.transaction_begin_time, at.transaction_type,
       at.transaction_state, st.is_user_transaction, s.login_name, s.host_name, s.program_name,
       s.status AS sess_status, s.last_request_end_time, r.request_id, r.status AS req_status,
       r.command, r.wait_type, r.blocking_session_id,
       COALESCE(r.transaction_isolation_level, s.transaction_isolation_level) AS isolation,
       SYSDATETIME() AS now, lb.log_bytes, dn.dbs,
       CASE WHEN r.request_id IS NULL OR r.statement_start_offset IS NULL THEN t.text
            ELSE SUBSTRING(t.text, r.statement_start_offset / 2 + 1,
                 (CASE WHEN r.statement_end_offset = -1 THEN DATALENGTH(t.text)
                       ELSE r.statement_end_offset END - r.statement_start_offset) / 2 + 1)
       END AS statement
FROM sys.dm_tran_session_transactions AS st
JOIN sys.dm_tran_active_transactions AS at ON at.transaction_id = st.transaction_id
JOIN sys.dm_exec_sessions AS s ON s.session_id = st.session_id
LEFT JOIN sys.dm_exec_requests AS r ON r.session_id = st.session_id
OUTER APPLY (SELECT SUM(d.database_transaction_log_bytes_used
                        + d.database_transaction_log_bytes_reserved) AS log_bytes
             FROM sys.dm_tran_database_transactions AS d
             WHERE d.transaction_id = at.transaction_id) AS lb
OUTER APPLY (SELECT STUFF((SELECT N',' + DB_NAME(d.database_id)
                           FROM sys.dm_tran_database_transactions AS d
                           WHERE d.transaction_id = at.transaction_id
                           FOR XML PATH(''), TYPE).value('.', 'nvarchar(max)'), 1, 1, N'') AS dbs) AS dn
OUTER APPLY (SELECT TOP (1) cn.most_recent_sql_handle
             FROM sys.dm_exec_connections AS cn WHERE cn.session_id = s.session_id) AS c
OUTER APPLY sys.dm_exec_sql_text(COALESCE(r.sql_handle, c.most_recent_sql_handle)) AS t
WHERE st.session_id <> @@SPID
