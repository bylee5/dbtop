/* postgresqltop */
SELECT s.slot_name AS name, COALESCE(s.database::text, '') AS addr,
       CASE WHEN s.active THEN 'active' ELSE 'inactive' END AS state, s.slot_type AS sync,
       s.active, s.active_pid, s.plugin, {wal_status} AS wal_status,
       pg_wal_lsn_diff(cur.lsn, s.restart_lsn) AS retained,
       s.restart_lsn::text, s.confirmed_flush_lsn::text
FROM pg_replication_slots AS s, (SELECT CASE WHEN pg_is_in_recovery() THEN pg_last_wal_receive_lsn() ELSE pg_current_wal_lsn() END AS lsn) AS cur
ORDER BY s.slot_name
