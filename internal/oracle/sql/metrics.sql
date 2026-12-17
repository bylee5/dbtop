/* oracletop */
SELECT 'stat' AS k, name AS n, value AS v FROM v$sysstat
 WHERE name IN ('execute count', 'user commits', 'user rollbacks', 'user calls', 'parse count (total)', 'parse count (hard)',
       'parse count (failures)', 'logons cumulative', 'session logical reads', 'consistent gets', 'db block gets', 'db block changes',
       'physical reads', 'physical reads cache', 'physical reads direct', 'physical writes', 'physical read total bytes',
       'physical write total bytes', 'physical read total IO requests', 'physical write total IO requests',
       'redo size', 'redo writes', 'redo log space requests', 'sorts (memory)', 'sorts (disk)', 'table scans (long tables)',
       'index fast full scans (full)', 'enqueue waits', 'enqueue deadlocks', 'enqueue timeouts', 'free buffer requested',
       'free buffer inspected', 'dirty buffers inspected', 'DBWR checkpoint buffers written', 'undo change vector size',
       'session cursor cache hits', 'gc cr blocks received', 'gc current blocks received',
       'SQL*Net roundtrips to/from client', 'workarea executions - onepass', 'workarea executions - multipass')
UNION ALL
SELECT 'time', stat_name, value FROM v$sys_time_model
 WHERE stat_name IN ('DB time', 'DB CPU', 'background elapsed time', 'background cpu time', 'sql execute elapsed time',
       'parse time elapsed', 'hard parse elapsed time', 'PL/SQL execution elapsed time')
UNION ALL
SELECT 'os', stat_name, value FROM v$osstat
 WHERE stat_name IN ('NUM_CPUS', 'LOAD', 'BUSY_TIME', 'IDLE_TIME', 'IOWAIT_TIME', 'PHYSICAL_MEMORY_BYTES', 'FREE_MEMORY_BYTES')
UNION ALL
SELECT 'pga', name, value FROM v$pgastat
 WHERE name IN ('aggregate PGA target parameter', 'aggregate PGA auto target', 'total PGA inuse', 'total PGA allocated',
       'maximum PGA allocated', 'over allocation count', 'cache hit percentage', 'process count')
UNION ALL
SELECT 'sga', name, bytes FROM v$sgainfo
UNION ALL
SELECT 'limit', resource_name, current_utilization FROM v$resource_limit WHERE resource_name IN ('sessions', 'processes')
UNION ALL
SELECT 'max', resource_name, TO_NUMBER(TRIM(limit_value) DEFAULT NULL ON CONVERSION ERROR)
  FROM v$resource_limit WHERE resource_name IN ('sessions', 'processes')
UNION ALL
SELECT 'txn', 'open', COUNT(*) FROM v$transaction
UNION ALL
SELECT 'sess', n, v FROM (
  SELECT COUNT(*) AS total,
         NVL(SUM(CASE WHEN status = 'ACTIVE' AND NOT (state = 'WAITING' AND wait_class = 'Idle') THEN 1 END), 0) AS active,
         NVL(SUM(CASE WHEN blocking_session_status = 'VALID' AND state = 'WAITING' AND wait_class NOT IN ('Commit', 'Idle') THEN 1 END), 0) AS blocked
    FROM v$session WHERE type = 'USER' AND (program IS NULL OR program <> 'oracletop')
  ) UNPIVOT (v FOR n IN (total AS 'user', active AS 'active', blocked AS 'blocked'))
