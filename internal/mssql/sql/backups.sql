/* mssqltop */
SELECT database_name,
       MAX(CASE WHEN type = 'D' THEN backup_finish_date END) AS last_full,
       MAX(CASE WHEN type = 'I' THEN backup_finish_date END) AS last_diff,
       MAX(CASE WHEN type = 'L' THEN backup_finish_date END) AS last_log
FROM msdb.dbo.backupset
GROUP BY database_name
