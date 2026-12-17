/* oracletop */
SELECT NVL(MAX(tuned_undoretention) KEEP (DENSE_RANK LAST ORDER BY end_time), 0) AS tuned_retention, NVL(MAX(maxquerylen), 0) AS max_query_secs,
       NVL(SUM(ssolderrcnt), 0) AS too_old_errors, NVL(SUM(nospaceerrcnt), 0) AS no_space_errors
  FROM v$undostat WHERE begin_time > SYSDATE - 1
