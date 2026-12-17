/* mssqltop */
SELECT ag.name AS ag, ar.replica_server_name, ars.role_desc, ars.connected_state_desc,
       ars.synchronization_health_desc, ar.availability_mode_desc, ar.failover_mode_desc,
       DB_NAME(drs.database_id) AS db, drs.synchronization_state_desc, drs.is_suspended,
       drs.is_local, drs.log_send_queue_size, drs.log_send_rate, drs.redo_queue_size,
       drs.redo_rate, drs.last_commit_time
FROM sys.dm_hadr_database_replica_states AS drs
JOIN sys.availability_replicas AS ar ON ar.replica_id = drs.replica_id
JOIN sys.availability_groups AS ag ON ag.group_id = drs.group_id
LEFT JOIN sys.dm_hadr_availability_replica_states AS ars ON ars.replica_id = drs.replica_id
ORDER BY ag.name, db, ar.replica_server_name
