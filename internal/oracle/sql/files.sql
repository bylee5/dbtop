/* oracletop */
SELECT 'Data' AS kind, f.file# AS id, c.name AS pdb, t.name AS tablespace, f.name AS path, f.bytes, f.status,
       s.phyrds AS reads, s.phywrts AS writes, s.phyblkrd * f.block_size AS read_bytes, s.phyblkwrt * f.block_size AS write_bytes,
       s.readtim * 10 AS read_ms, s.writetim * 10 AS write_ms
  FROM v$filestat s
  JOIN v$datafile f ON f.file# = s.file#
  LEFT JOIN v$tablespace t ON t.ts# = f.ts# AND t.con_id = f.con_id
  LEFT JOIN v$containers c ON c.con_id = f.con_id
UNION ALL
SELECT 'Temp', f.file#, c.name, t.name, f.name, f.bytes, f.status,
       s.phyrds, s.phywrts, s.phyblkrd * f.block_size, s.phyblkwrt * f.block_size, s.readtim * 10, s.writetim * 10
  FROM v$tempstat s
  JOIN v$tempfile f ON f.file# = s.file#
  LEFT JOIN v$tablespace t ON t.ts# = f.ts# AND t.con_id = f.con_id
  LEFT JOIN v$containers c ON c.con_id = f.con_id
UNION ALL
SELECT 'Other', filetype_id, NULL, NULL, filetype_name, NULL, NULL,
       SUM(small_read_reqs + large_read_reqs), SUM(small_write_reqs + large_write_reqs),
       SUM(small_read_megabytes + large_read_megabytes) * 1048576, SUM(small_write_megabytes + large_write_megabytes) * 1048576,
       SUM(small_read_servicetime + large_read_servicetime), SUM(small_write_servicetime + large_write_servicetime)
  FROM v$iostat_file
 WHERE filetype_name NOT IN ('Data File', 'Temp File')
 GROUP BY filetype_id, filetype_name
