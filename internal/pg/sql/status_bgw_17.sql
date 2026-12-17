SELECT c.num_timed AS ckpt_timed, c.num_requested AS ckpt_req,
       c.buffers_written AS buf_ckpt, b.buffers_clean AS buf_clean, b.maxwritten_clean,
       NULL::bigint AS buf_backend, b.buffers_alloc AS buf_alloc,
       c.write_time AS ckpt_write_ms, c.sync_time AS ckpt_sync_ms
FROM pg_stat_bgwriter AS b CROSS JOIN pg_stat_checkpointer AS c
