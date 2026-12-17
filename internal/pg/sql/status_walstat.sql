(SELECT row_to_json(x) FROM (SELECT wal_records, wal_fpi, wal_buffers_full FROM pg_stat_wal) AS x)
