SELECT r.trx_mysql_thread_id AS waiting_thread, b.trx_mysql_thread_id AS blocking_thread,
       b.trx_state AS blocking_state, TIMESTAMPDIFF(SECOND, r.trx_wait_started, NOW()) AS wait_secs,
       wl.LOCK_MODE AS lock_mode, wl.LOCK_TYPE AS lock_type, wl.OBJECT_SCHEMA AS object_schema,
       wl.OBJECT_NAME AS object_name, wl.INDEX_NAME AS index_name, wl.LOCK_DATA AS lock_data
FROM performance_schema.data_lock_waits AS w
JOIN information_schema.INNODB_TRX AS r ON r.trx_id = w.REQUESTING_ENGINE_TRANSACTION_ID
JOIN information_schema.INNODB_TRX AS b ON b.trx_id = w.BLOCKING_ENGINE_TRANSACTION_ID
LEFT JOIN performance_schema.data_locks AS wl ON wl.ENGINE_LOCK_ID = w.REQUESTING_ENGINE_LOCK_ID
