/* oracletop */
SELECT q.*, c.name AS pdb, (SYSDATE - q.last_active_time) * 86400 AS ago
  FROM (SELECT sql_id, plan_hash_value, con_id, sql_text, executions, elapsed_time, cpu_time, user_io_wait_time, concurrency_wait_time,
               application_wait_time, cluster_wait_time, buffer_gets, disk_reads, direct_writes, rows_processed, fetches, parse_calls,
               invalidations, loads, version_count, sharable_mem, last_active_time
          FROM v$sqlstats
         WHERE sql_text NOT LIKE '/* oracletop */%'
         ORDER BY elapsed_time DESC) q
  LEFT JOIN v$containers c ON c.con_id = q.con_id
 WHERE ROWNUM <= 200
