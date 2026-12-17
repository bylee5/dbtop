/* oracletop */
SELECT sql_id, sql_fulltext
  FROM (SELECT sql_id, sql_fulltext, ROW_NUMBER() OVER (PARTITION BY sql_id ORDER BY child_number) AS n FROM v$sql
         WHERE sql_id IN (:1, :2, :3, :4, :5, :6, :7, :8, :9, :10, :11, :12, :13, :14, :15, :16, :17, :18, :19, :20))
 WHERE n = 1
