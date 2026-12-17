SELECT checkpoints_timed AS ckpt_timed, checkpoints_req AS ckpt_req,
       buffers_checkpoint AS buf_ckpt, buffers_clean AS buf_clean, maxwritten_clean,
       buffers_backend AS buf_backend, buffers_alloc AS buf_alloc,
       checkpoint_write_time AS ckpt_write_ms, checkpoint_sync_time AS ckpt_sync_ms
FROM pg_stat_bgwriter
