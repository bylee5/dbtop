/* oracletop */
SELECT name, role, action, type, client_role, thread# AS thread, sequence# AS seq, block# AS block, block_count, delay_mins
  FROM v$dataguard_process
 WHERE action <> 'IDLE' OR role IN ('managed recovery', 'recovery coordinator', 'recovery apply slave', 'RFS ping', 'async ORL multi')
 ORDER BY role, name
