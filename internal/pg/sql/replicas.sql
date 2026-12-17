/* postgresqltop */
SELECT DISTINCT host(client_addr) AS addr FROM pg_stat_replication WHERE client_addr IS NOT NULL
