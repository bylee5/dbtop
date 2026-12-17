/* postgresqltop */
SELECT d.oid, CASE WHEN has_database_privilege(d.oid, 'CONNECT') THEN pg_database_size(d.oid) END AS size
FROM pg_database AS d
