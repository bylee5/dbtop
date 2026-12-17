/* postgresqltop */
SELECT a.pid, a.datname::text, a.usename::text, a.application_name, host(a.client_addr) AS client_addr,
       a.backend_type, a.state, a.wait_event_type, a.wait_event,
       extract(epoch FROM clock_timestamp() - a.xact_start) AS xact_secs,
       extract(epoch FROM clock_timestamp() - a.state_change) AS state_secs,
       a.backend_xid::text AS backend_xid, age(a.backend_xmin)::bigint AS xmin_age,
       a.query, false AS prepared, NULL::text AS gid
FROM pg_stat_activity AS a
WHERE a.pid <> pg_backend_pid() AND a.xact_start IS NOT NULL
UNION ALL
SELECT 0, p.database::text, p.owner::text, NULL, NULL, NULL, 'prepared', NULL, NULL,
       extract(epoch FROM clock_timestamp() - p.prepared), NULL,
       p.transaction::text, age(p.transaction)::bigint, NULL, true, p.gid
FROM pg_prepared_xacts AS p
