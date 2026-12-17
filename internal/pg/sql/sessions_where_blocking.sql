a.wait_event_type = 'Lock' OR a.pid IN
       (SELECT unnest(pg_blocking_pids(w.pid)) FROM pg_stat_activity AS w WHERE w.wait_event_type = 'Lock')
