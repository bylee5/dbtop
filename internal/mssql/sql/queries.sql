/* mssqltop */
WITH qs AS (
  SELECT query_hash, sql_handle, plan_handle, statement_start_offset, statement_end_offset,
         ROW_NUMBER() OVER (PARTITION BY query_hash ORDER BY total_worker_time DESC) AS rn,
         SUM(execution_count) OVER (PARTITION BY query_hash) AS execs,
         SUM(total_worker_time) OVER (PARTITION BY query_hash) AS cpu_us,
         SUM(total_elapsed_time) OVER (PARTITION BY query_hash) AS elapsed_us,
         SUM(total_logical_reads) OVER (PARTITION BY query_hash) AS logical_reads,
         SUM(total_logical_writes) OVER (PARTITION BY query_hash) AS logical_writes,
         SUM(total_rows) OVER (PARTITION BY query_hash) AS [rows],
         COUNT(*) OVER (PARTITION BY query_hash) AS plans,
         MAX(last_execution_time) OVER (PARTITION BY query_hash) AS last_exec
  FROM sys.dm_exec_query_stats)
SELECT TOP (200) CONVERT(varchar(20), qs.query_hash, 1) AS query_hash, qs.execs, qs.cpu_us,
       qs.elapsed_us, qs.logical_reads, qs.logical_writes, qs.[rows], qs.plans, qs.last_exec,
       DB_NAME(TRY_CAST(pa.value AS int)) AS db,
       SUBSTRING(t.text, qs.statement_start_offset / 2 + 1,
                 (CASE WHEN qs.statement_end_offset = -1 THEN DATALENGTH(t.text)
                       ELSE qs.statement_end_offset END - qs.statement_start_offset) / 2 + 1) AS statement,
       CONVERT(varchar(130), qs.plan_handle, 1) AS plan_handle
FROM qs
CROSS APPLY sys.dm_exec_sql_text(qs.sql_handle) AS t
OUTER APPLY (SELECT value FROM sys.dm_exec_plan_attributes(qs.plan_handle)
             WHERE attribute = N'dbid') AS pa
WHERE qs.rn = 1
  AND t.text NOT LIKE N'/* mssqltop */%'  -- 우리 자신의 모니터링 쿼리는 숨긴다
ORDER BY qs.cpu_us DESC
