SELECT ml.OBJECT_SCHEMA AS object_schema, ml.OBJECT_NAME AS object_name,
       ml.LOCK_TYPE AS lock_type, ml.LOCK_STATUS AS lock_status, ml.LOCK_DURATION AS lock_duration,
       t.PROCESSLIST_ID AS processlist_id, t.PROCESSLIST_TIME AS wait_secs
FROM performance_schema.metadata_locks AS ml
JOIN performance_schema.threads AS t ON t.THREAD_ID = ml.OWNER_THREAD_ID
WHERE ml.OBJECT_TYPE = 'TABLE' AND t.PROCESSLIST_ID IS NOT NULL
  AND (ml.OBJECT_SCHEMA, ml.OBJECT_NAME) IN
      (SELECT OBJECT_SCHEMA, OBJECT_NAME FROM performance_schema.metadata_locks
       WHERE LOCK_STATUS = 'PENDING' AND OBJECT_TYPE = 'TABLE')
