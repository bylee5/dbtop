/* oracletop */
SELECT c.name AS pdb, s.tablespace_name, SUM(s.used_blocks * t.block_size) AS used_bytes, SUM(s.current_users) AS users
  FROM v$sort_segment s
  JOIN cdb_tablespaces t ON t.con_id = s.con_id AND t.tablespace_name = s.tablespace_name
  LEFT JOIN v$containers c ON c.con_id = s.con_id
 GROUP BY c.name, s.tablespace_name
