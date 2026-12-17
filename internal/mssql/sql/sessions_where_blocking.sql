r.blocking_session_id > 0 OR s.session_id IN
       (SELECT blocking_session_id FROM sys.dm_exec_requests WHERE blocking_session_id > 0)
