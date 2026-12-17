/* postgresqltop */
SELECT d.oid, d.datname, d.datconnlimit, d.datallowconn, d.datistemplate,
       age(d.datfrozenxid) AS xid_age, s.numbackends, s.xact_commit, s.xact_rollback,
       s.blks_read, s.blks_hit, s.tup_returned, s.tup_fetched, s.tup_inserted, s.tup_updated,
       s.tup_deleted, s.temp_files, s.temp_bytes, s.deadlocks, s.conflicts,
       extract(epoch FROM clock_timestamp() - s.stats_reset) AS stats_reset_secs
FROM pg_database AS d
LEFT JOIN pg_stat_database AS s ON s.datid = d.oid
