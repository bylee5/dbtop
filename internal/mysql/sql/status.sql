SELECT UNIX_TIMESTAMP(NOW(6)) AS ts,
       NOW() AS now,
       @@hostname AS host,
       @@port AS port,
       VERSION() AS version,
       @@version_comment AS version_comment,
       CONNECTION_ID() AS my_id,
       (SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE COMMAND LIKE 'Binlog Dump%') AS replicas;
SHOW GLOBAL STATUS
