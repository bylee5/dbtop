/* oracletop */
SELECT s.sid, s.serial# AS serial, s.type, s.status, s.username, c.name AS pdb, s.machine, s.osuser, s.program, s.module, s.action,
       s.sql_id, s.prev_sql_id, s.last_call_et, s.event, s.wait_class, s.state, s.con_id,
       t.xidusn || '.' || t.xidslot || '.' || t.xidsqn AS xid, t.status AS txn_status, t.name AS txn_name,
       t.start_date, (SYSDATE - t.start_date) * 86400 AS open_secs,
       t.used_ublk AS undo_blocks, t.used_urec AS undo_records, t.used_ublk * (SELECT TO_NUMBER(value) FROM v$parameter WHERE name = 'db_block_size') AS undo_bytes,
       t.log_io, t.phy_io, t.cr_get, t.cr_change, BITAND(t.flag, 128) AS rolling_back,
       (SELECT COUNT(*) FROM v$session w WHERE w.blocking_session = s.sid AND w.blocking_session_status = 'VALID') AS blocking
  FROM v$transaction t
  JOIN v$session s ON s.taddr = t.addr
  LEFT JOIN v$containers c ON c.con_id = s.con_id
