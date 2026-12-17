/* postgresqltop */
SELECT r.pid, r.application_name AS name,
       COALESCE(host(r.client_addr), r.client_hostname, 'local') AS addr, r.state,
       r.sync_state AS sync, r.usename,
       pg_wal_lsn_diff(cur.lsn, r.sent_lsn) AS sent_bytes,
       pg_wal_lsn_diff(cur.lsn, r.write_lsn) AS write_bytes,
       pg_wal_lsn_diff(cur.lsn, r.flush_lsn) AS flush_bytes,
       pg_wal_lsn_diff(cur.lsn, r.replay_lsn) AS replay_bytes,
       extract(epoch FROM r.write_lag) AS write_lag, extract(epoch FROM r.flush_lag) AS flush_lag,
       extract(epoch FROM r.replay_lag) AS replay_lag,
       r.sent_lsn::text, r.write_lsn::text, r.flush_lsn::text, r.replay_lsn::text,
       extract(epoch FROM clock_timestamp() - r.backend_start) AS connected_secs
FROM pg_stat_replication AS r, (SELECT CASE WHEN pg_is_in_recovery() THEN pg_last_wal_receive_lsn() ELSE pg_current_wal_lsn() END AS lsn) AS cur
ORDER BY r.application_name, r.pid
