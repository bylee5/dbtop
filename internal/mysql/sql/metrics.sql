SELECT * FROM information_schema.INNODB_METRICS WHERE NAME IN (
  'trx_rseg_history_len', 'lock_deadlocks', 'lock_timeouts', 'log_lsn_checkpoint_age')
