/* postgresqltop */
SELECT a.pid, a.datname, a.usename, a.application_name, host(a.client_addr) AS client_addr,
       a.client_hostname, a.client_port, a.backend_type, a.state, a.wait_event_type, a.wait_event,
       extract(epoch FROM clock_timestamp() - a.query_start) AS query_secs,
       extract(epoch FROM clock_timestamp() - a.state_change) AS state_secs,
       extract(epoch FROM clock_timestamp() - a.xact_start) AS xact_secs,
       extract(epoch FROM clock_timestamp() - a.backend_start) AS backend_secs,
       a.backend_xid::text AS backend_xid, age(a.backend_xmin) AS xmin_age,
       CASE WHEN a.wait_event_type = 'Lock' THEN pg_blocking_pids(a.pid) END AS blockers,
       {lock_cols},
       a.query
FROM pg_stat_activity AS a
{lock_join}
WHERE a.pid <> pg_backend_pid() AND ({where})
