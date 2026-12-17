/* postgresqltop */
SELECT w.pid, COALESCE(w.slot_name, '') AS name, {sender} AS addr, w.status AS state,
       'upstream' AS sync,
       pg_wal_lsn_diff(pg_last_wal_receive_lsn(), pg_last_wal_replay_lsn()) AS replay_bytes,
       CASE WHEN pg_last_wal_receive_lsn() = pg_last_wal_replay_lsn() THEN 0
            ELSE extract(epoch FROM clock_timestamp() - pg_last_xact_replay_timestamp()) END AS replay_lag,
       pg_is_wal_replay_paused() AS replay_paused,
       pg_last_wal_receive_lsn()::text AS receive_lsn, pg_last_wal_replay_lsn()::text AS replay_lsn,
       extract(epoch FROM clock_timestamp() - w.last_msg_receipt_time) AS last_msg_secs
FROM pg_stat_wal_receiver AS w
