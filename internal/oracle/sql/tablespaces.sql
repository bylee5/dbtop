/* oracletop */
SELECT c.name AS pdb, t.tablespace_name, t.contents, t.status, t.bigfile, t.block_size, t.extent_management, t.segment_space_management,
       f.files, f.bytes, f.max_bytes, f.autoextend, m.used_space * t.block_size AS used_bytes, m.tablespace_size * t.block_size AS limit_bytes,
       m.used_percent
  FROM cdb_tablespaces t
  LEFT JOIN cdb_tablespace_usage_metrics m ON m.con_id = t.con_id AND m.tablespace_name = t.tablespace_name
  LEFT JOIN (SELECT con_id, tablespace_name, COUNT(*) AS files, SUM(bytes) AS bytes, SUM(GREATEST(bytes, maxbytes)) AS max_bytes,
                    MAX(autoextensible) AS autoextend
               FROM (SELECT con_id, tablespace_name, bytes, maxbytes, autoextensible FROM cdb_data_files
                     UNION ALL SELECT con_id, tablespace_name, bytes, maxbytes, autoextensible FROM cdb_temp_files)
              GROUP BY con_id, tablespace_name) f ON f.con_id = t.con_id AND f.tablespace_name = t.tablespace_name
  LEFT JOIN v$containers c ON c.con_id = t.con_id
