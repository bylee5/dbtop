/* mssqltop */
SELECT TOP (12) type, SUM(pages_kb) AS kb
FROM sys.dm_os_memory_clerks GROUP BY type ORDER BY kb DESC
