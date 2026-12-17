OUTER APPLY (SELECT TOP (1) l.request_mode, l.resource_type
             FROM sys.dm_tran_locks AS l
             WHERE l.request_session_id = s.session_id AND l.request_status = N'WAIT') AS lk
