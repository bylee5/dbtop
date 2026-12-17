/* oracletop */
SELECT s.dest_id, s.dest_name, s.status, s.type, s.database_mode, s.recovery_mode, s.protection_mode, s.destination, s.db_unique_name,
       s.archived_thread# AS archived_thread, s.archived_seq# AS archived_seq, s.applied_thread# AS applied_thread, s.applied_seq# AS applied_seq,
       s.synchronization_status, s.synchronized, s.gap_status, s.error, d.transmit_mode, d.affirm, d.delay_mins, d.valid_role
  FROM v$archive_dest_status s
  JOIN v$archive_dest d ON d.dest_id = s.dest_id
 WHERE s.type <> 'LOCAL' AND s.status <> 'INACTIVE'
 ORDER BY s.dest_id
