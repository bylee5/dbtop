/* postgresqltop */
SELECT s.queryid::text AS queryid, s.dbid, s.userid, d.datname, r.rolname, s.calls,
       s.{total} AS total_ms, s.rows, s.shared_blks_hit, s.shared_blks_read, s.temp_blks_written,
       s.query
FROM {schema}.pg_stat_statements AS s
LEFT JOIN pg_database AS d ON d.oid = s.dbid
LEFT JOIN pg_roles AS r ON r.oid = s.userid
WHERE s.query NOT LIKE '/* postgresqltop */%' {top}
ORDER BY s.{total} DESC
LIMIT 200
