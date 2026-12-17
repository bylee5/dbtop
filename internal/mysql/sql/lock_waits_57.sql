SELECT r.trx_mysql_thread_id AS waiting_thread, b.trx_mysql_thread_id AS blocking_thread,
       b.trx_state AS blocking_state, TIMESTAMPDIFF(SECOND, r.trx_wait_started, NOW()) AS wait_secs,
       l.lock_mode AS lock_mode, l.lock_type AS lock_type, l.lock_table AS object_name,
       l.lock_index AS index_name, l.lock_data AS lock_data
FROM information_schema.INNODB_LOCK_WAITS AS w
JOIN information_schema.INNODB_TRX AS r ON r.trx_id = w.requesting_trx_id
JOIN information_schema.INNODB_TRX AS b ON b.trx_id = w.blocking_trx_id
LEFT JOIN information_schema.INNODB_LOCKS AS l ON l.lock_id = w.requested_lock_id
