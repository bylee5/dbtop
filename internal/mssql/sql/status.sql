/* mssqltop */
SET NOCOUNT ON;
SELECT @@SERVERNAME AS host,
       CAST(SERVERPROPERTY('MachineName') AS nvarchar(128)) AS machine,
       CAST(SERVERPROPERTY('ProductVersion') AS nvarchar(128)) AS version,
       CAST(SERVERPROPERTY('ProductLevel') AS nvarchar(128)) AS level,
       CAST(SERVERPROPERTY('Edition') AS nvarchar(128)) AS edition,
       CAST(ISNULL(SERVERPROPERTY('IsHadrEnabled'), 0) AS int) AS hadr,
       SYSDATETIME() AS now, i.ms_ticks, i.sqlserver_start_time AS start_time, i.cpu_count,
       i.physical_memory_kb, i.committed_kb, i.committed_target_kb
FROM sys.dm_os_sys_info AS i;
SELECT RTRIM(object_name) AS o, RTRIM(counter_name) AS c, RTRIM(instance_name) AS i, cntr_value AS v
FROM sys.dm_os_performance_counters
WHERE counter_name IN ({counters})
  AND RTRIM(instance_name) IN (N'', N'_Total');
SELECT (SELECT COUNT(*) FROM sys.dm_exec_sessions WHERE is_user_process = 1) AS [user],
       (SELECT COUNT(*) FROM sys.dm_exec_requests AS r
          JOIN sys.dm_exec_sessions AS s ON s.session_id = r.session_id
         WHERE s.is_user_process = 1 AND r.session_id <> @@SPID) AS active,
       (SELECT COUNT(*) FROM sys.dm_exec_requests WHERE blocking_session_id > 0) AS blocked,
       (SELECT COUNT(*) FROM sys.dm_tran_session_transactions WHERE session_id <> @@SPID) AS open_tran,
       SUM(runnable_tasks_count) AS runnable, SUM(current_workers_count) AS workers,
       SUM(pending_disk_io_count) AS pending_io
FROM sys.dm_os_schedulers WHERE status = N'VISIBLE ONLINE';
SELECT SUM(num_of_reads) AS reads, SUM(num_of_bytes_read) AS bytes_read,
       SUM(io_stall_read_ms) AS stall_read_ms, SUM(num_of_writes) AS writes,
       SUM(num_of_bytes_written) AS bytes_written, SUM(io_stall_write_ms) AS stall_write_ms
FROM sys.dm_io_virtual_file_stats(NULL, NULL);
SELECT pm.physical_memory_in_use_kb AS process_kb, pm.memory_utilization_percentage AS util_pct,
       sm.total_physical_memory_kb AS sys_total_kb, sm.available_physical_memory_kb AS sys_avail_kb,
       sm.system_memory_state_desc AS sys_state
FROM sys.dm_os_process_memory AS pm CROSS JOIN sys.dm_os_sys_memory AS sm;
SELECT TOP (1)
       x.record.value('(./Record/SchedulerMonitorEvent/SystemHealth/ProcessUtilization)[1]', 'int') AS sql,
       x.record.value('(./Record/SchedulerMonitorEvent/SystemHealth/SystemIdle)[1]', 'int') AS idle
FROM (SELECT [timestamp], CONVERT(xml, record) AS record FROM sys.dm_os_ring_buffers
      WHERE ring_buffer_type = N'RING_BUFFER_SCHEDULER_MONITOR'
        AND record LIKE N'%<SystemHealth>%') AS x
ORDER BY x.[timestamp] DESC;
SELECT TOP (1) ars.role_desc AS role, ag.name AS ag
FROM sys.dm_hadr_availability_replica_states AS ars
JOIN sys.availability_groups AS ag ON ag.group_id = ars.group_id
WHERE ars.is_local = 1;
SELECT wait_type, waiting_tasks_count, wait_time_ms, signal_wait_time_ms
FROM sys.dm_os_wait_stats WHERE wait_time_ms > 0;
