/* oracletop */
SELECT s.sid, s.serial# AS serial, s.inst_id, s.type, s.status, s.username, s.schemaname, c.name AS pdb, s.machine, s.osuser, s.program,
       s.module, s.action, s.client_info, s.client_identifier, s.service_name, s.logon_time, s.command, s.sql_id, s.sql_child_number,
       s.prev_sql_id, s.sql_exec_start, (SYSDATE - s.sql_exec_start) * 86400 AS sql_secs, s.last_call_et,
       s.event, s.wait_class, s.state, s.p1text, s.p1, s.p2text, s.p2, s.p3text, s.p3,
       CASE WHEN s.state = 'WAITING' THEN s.wait_time_micro END AS wait_micro,
       CASE WHEN s.blocking_session_status = 'VALID' THEN s.blocking_session END AS blocking_session,
       CASE WHEN s.blocking_session_status = 'VALID' THEN s.blocking_instance END AS blocking_instance,
       CASE WHEN s.final_blocking_session_status = 'VALID' THEN s.final_blocking_session END AS final_blocking_session,
       s.row_wait_obj# AS row_wait_obj, s.con_id, NVL2(s.taddr, 1, 0) AS in_txn, s.resource_consumer_group,
       p.spid, p.pga_used_mem, p.pga_alloc_mem,
       i.block_gets + i.consistent_gets AS logical_reads, i.physical_reads, i.block_changes
  FROM {views}
  LEFT JOIN v$containers c ON c.con_id = s.con_id
 WHERE {where}
