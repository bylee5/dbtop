/* oracletop */
SELECT l.group# AS grp, l.thread# AS thread, l.sequence# AS seq, l.bytes, l.members, l.archived, l.status, l.first_time,
       (SYSDATE - l.first_time) * 86400 AS age,
       (SELECT COUNT(*) FROM v$log_history h WHERE h.first_time > SYSDATE - 1 / 24 AND h.thread# = l.thread#) AS switches_hour,
       (SELECT COUNT(*) FROM v$log_history h WHERE h.first_time > SYSDATE - 1 AND h.thread# = l.thread#) AS switches_day
  FROM v$log l
 ORDER BY l.thread#, l.group#
