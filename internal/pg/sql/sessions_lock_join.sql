LEFT JOIN LATERAL (
    SELECT l.locktype AS lock_type, l.mode AS lock_mode,
           CASE WHEN l.relation IS NOT NULL THEN
                    CASE WHEN l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
                         THEN l.relation::regclass::text ELSE 'oid ' || l.relation::text END
                    || CASE WHEN l.page IS NOT NULL THEN ' (' || l.page || ',' || COALESCE(l.tuple::text, '') || ')'
                            ELSE '' END
                WHEN l.transactionid IS NOT NULL THEN 'xid ' || l.transactionid::text
                WHEN l.virtualxid IS NOT NULL THEN 'vxid ' || l.virtualxid
                WHEN l.objid IS NOT NULL THEN l.classid::regclass::text || ' ' || l.objid::text
                ELSE l.locktype END AS lock_target
    FROM pg_locks AS l WHERE l.pid = a.pid AND NOT l.granted LIMIT 1) AS lk ON true
