/* postgresqltop */
SELECT current_setting('server_version_num')::int AS version_num,
       current_setting('server_version') AS version,
       extract(epoch FROM clock_timestamp()) AS now,
       extract(epoch FROM pg_postmaster_start_time()) AS start_time,
       pg_is_in_recovery() AS in_recovery,
       current_setting('max_connections')::int AS max_connections,
       pg_size_bytes(current_setting('shared_buffers')) AS shared_buffers,
       current_setting('block_size')::int AS block_size,
       current_setting('cluster_name') AS cluster_name,
       inet_server_addr()::text AS server_addr,
       current_setting('port')::int AS port,
       current_database() AS dbname,
       pg_wal_lsn_diff(COALESCE(CASE WHEN pg_is_in_recovery() THEN pg_last_wal_replay_lsn()
                                     ELSE pg_current_wal_lsn() END, '0/0'), '0/0') AS wal_lsn,
       (SELECT max(age(datfrozenxid)) FROM pg_database) AS max_xid_age,
       current_setting('autovacuum_freeze_max_age')::bigint AS freeze_max_age,
       (SELECT count(*) FROM pg_locks WHERE NOT granted) AS lock_waits,
       CASE WHEN pg_is_in_recovery() THEN
            CASE WHEN pg_last_wal_receive_lsn() = pg_last_wal_replay_lsn() THEN 0
                 ELSE extract(epoch FROM clock_timestamp() - pg_last_xact_replay_timestamp()) END
       END AS replay_delay,
       CASE WHEN pg_is_in_recovery() THEN (SELECT status FROM pg_stat_wal_receiver LIMIT 1) END AS receiver,
       (SELECT row_to_json(d) FROM (
          SELECT sum(xact_commit) AS commits, sum(xact_rollback) AS rollbacks,
                 sum(blks_read) AS blks_read, sum(blks_hit) AS blks_hit,
                 sum(tup_returned) AS tup_returned, sum(tup_fetched) AS tup_fetched,
                 sum(tup_inserted) AS tup_inserted, sum(tup_updated) AS tup_updated,
                 sum(tup_deleted) AS tup_deleted, sum(conflicts) AS conflicts,
                 sum(temp_files) AS temp_files, sum(temp_bytes) AS temp_bytes,
                 sum(deadlocks) AS deadlocks, sum(blk_read_time) AS blk_read_time,
                 sum(blk_write_time) AS blk_write_time
          FROM pg_stat_database) AS d) AS db,
       (SELECT row_to_json(a) FROM (
          SELECT count(*) FILTER (WHERE backend_type = 'client backend') AS client,
                 count(*) FILTER (WHERE backend_type = 'client backend' AND state = 'active') AS active,
                 count(*) FILTER (WHERE state = 'idle') AS idle,
                 count(*) FILTER (WHERE state LIKE 'idle in transaction%') AS idle_in_txn,
                 count(*) FILTER (WHERE wait_event_type = 'Lock') AS lock_waiting,
                 count(*) FILTER (WHERE backend_type = 'autovacuum worker') AS autovacuum,
                 count(*) AS total,
                 COALESCE(max(extract(epoch FROM clock_timestamp() - xact_start))
                          FILTER (WHERE backend_type = 'client backend'), 0) AS longest_xact,
                 COALESCE(max(extract(epoch FROM clock_timestamp() - query_start))
                          FILTER (WHERE backend_type = 'client backend' AND state = 'active'), 0) AS longest_query,
                 COALESCE(max(age(backend_xmin)), 0) AS oldest_xmin_age
          FROM pg_stat_activity WHERE pid <> pg_backend_pid()) AS a) AS act,
       (SELECT COALESCE(json_object_agg(k, c), '{}'::json) FROM (
          SELECT COALESCE(wait_event_type || ':' || wait_event, 'CPU') AS k, count(*) AS c
          FROM pg_stat_activity
          WHERE pid <> pg_backend_pid()
            AND (state = 'active'
                 OR (state IS NULL AND backend_type <> 'client backend'
                     AND wait_event_type IS DISTINCT FROM 'Activity'))
          GROUP BY 1) AS w) AS waits,
       (SELECT row_to_json(b) FROM ({bgw}) AS b) AS bgw,
       {walstat} AS walstat,
       (SELECT row_to_json(r) FROM (
          SELECT count(*) AS replicas, max(extract(epoch FROM replay_lag)) AS max_replay_lag,
                 max(pg_wal_lsn_diff(CASE WHEN pg_is_in_recovery() THEN pg_last_wal_receive_lsn() ELSE pg_current_wal_lsn() END, replay_lsn)) AS max_replay_bytes
          FROM pg_stat_replication) AS r) AS repl,
       (SELECT row_to_json(s) FROM (
          SELECT count(*) AS slots, count(*) FILTER (WHERE NOT active) AS inactive,
                 max(pg_wal_lsn_diff(CASE WHEN pg_is_in_recovery() THEN pg_last_wal_receive_lsn() ELSE pg_current_wal_lsn() END, restart_lsn)) AS max_retained
          FROM pg_replication_slots) AS s) AS slots
