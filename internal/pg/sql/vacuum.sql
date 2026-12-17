/* postgresqltop */
SELECT s.relid, s.schemaname || '.' || s.relname AS name, s.n_live_tup, s.n_dead_tup,
       s.n_mod_since_analyze, s.vacuum_count, s.autovacuum_count,
       extract(epoch FROM clock_timestamp() - s.last_vacuum) AS last_vacuum_secs,
       extract(epoch FROM clock_timestamp() - s.last_autovacuum) AS last_autovacuum_secs,
       extract(epoch FROM clock_timestamp() - s.last_analyze) AS last_analyze_secs,
       extract(epoch FROM clock_timestamp() - s.last_autoanalyze) AS last_autoanalyze_secs,
       age(c.relfrozenxid) AS xid_age, pg_total_relation_size(s.relid) AS size,
       p.pid AS vac_pid, p.phase, p.heap_blks_total, p.heap_blks_scanned, p.heap_blks_vacuumed,
       p.index_vacuum_count, extract(epoch FROM clock_timestamp() - a.xact_start) AS vac_secs,
       a.backend_type AS vac_backend
FROM pg_stat_user_tables AS s
JOIN pg_class AS c ON c.oid = s.relid
LEFT JOIN pg_stat_progress_vacuum AS p
       ON p.relid = s.relid AND p.datid = (SELECT oid FROM pg_database WHERE datname = current_database())
LEFT JOIN pg_stat_activity AS a ON a.pid = p.pid
ORDER BY (p.pid IS NOT NULL) DESC, s.n_dead_tup DESC, age(c.relfrozenxid) DESC
LIMIT 300
