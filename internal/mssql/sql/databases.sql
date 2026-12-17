/* mssqltop */
SELECT d.name, d.database_id, d.state_desc, d.recovery_model_desc, d.compatibility_level,
       d.log_reuse_wait_desc, d.is_read_only, d.create_date, d.collation_name,
       CAST(SUM(CASE WHEN mf.type = 1 THEN 0 ELSE CAST(mf.size AS bigint) END) * 8192 AS bigint) AS data_bytes,
       CAST(SUM(CASE WHEN mf.type = 1 THEN CAST(mf.size AS bigint) ELSE 0 END) * 8192 AS bigint) AS log_bytes,
       COUNT(mf.file_id) AS files
FROM sys.databases AS d
LEFT JOIN sys.master_files AS mf ON mf.database_id = d.database_id
GROUP BY d.name, d.database_id, d.state_desc, d.recovery_model_desc, d.compatibility_level,
         d.log_reuse_wait_desc, d.is_read_only, d.create_date, d.collation_name
