/* oracletop */
SELECT i.instance_name, i.instance_number, i.host_name, i.version, i.version_full, i.edition, i.status AS instance_status,
       i.startup_time, (SYSDATE - i.startup_time) * 86400 AS uptime, i.thread# AS thread,
       d.name AS db_name, d.db_unique_name, d.database_role, d.open_mode, d.log_mode, d.force_logging, d.flashback_on,
       d.protection_mode, d.protection_level, d.switchover_status, d.dataguard_broker, d.cdb,
       SYS_CONTEXT('USERENV', 'CON_NAME') AS container, SYS_CONTEXT('USERENV', 'CON_ID') AS con_id,
       SYSDATE AS now, t.hsecs
  FROM v$instance i CROSS JOIN v$database d CROSS JOIN v$timer t
