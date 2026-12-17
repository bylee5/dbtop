SELECT trx_mysql_thread_id, trx_started, trx_state, trx_rows_locked, trx_rows_modified, NOW() AS now FROM information_schema.INNODB_TRX
