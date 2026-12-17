/* mssqltop */
SELECT vfs.database_id, vfs.file_id, DB_NAME(vfs.database_id) AS db, mf.name AS file_name,
       mf.type_desc, mf.physical_name, vfs.size_on_disk_bytes AS size_bytes,
       vfs.num_of_reads, vfs.num_of_bytes_read, vfs.io_stall_read_ms,
       vfs.num_of_writes, vfs.num_of_bytes_written, vfs.io_stall_write_ms
FROM sys.dm_io_virtual_file_stats(NULL, NULL) AS vfs
JOIN sys.master_files AS mf ON mf.database_id = vfs.database_id AND mf.file_id = vfs.file_id
