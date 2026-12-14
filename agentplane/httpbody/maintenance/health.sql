-- Read on the staging primary with psql -XAtq -v ON_ERROR_STOP=1.
-- The caller supplies the observation time and validates disk freshness.
WITH slots AS (
    SELECT s.slot_type, s.restart_lsn, r.replay_lsn,
           (s.active AND s.wal_status IN ('reserved', 'extended')
            AND s.restart_lsn IS NOT NULL AND r.state = 'streaming'
            AND (s.slot_type <> 'physical' OR r.replay_lsn IS NOT NULL)) IS TRUE AS healthy
    FROM pg_replication_slots s
    LEFT JOIN pg_stat_replication r ON r.pid = s.active_pid
), replication AS (
    SELECT bool_and(healthy)
               AND count(*) FILTER (WHERE slot_type = 'physical') >= 1
               AND count(*) FILTER (WHERE slot_type = 'logical') >= 1 AS slots_ok,
           max(pg_wal_lsn_diff(pg_current_wal_lsn(), replay_lsn))
               FILTER (WHERE slot_type = 'physical') AS replica_lag_bytes,
           max(pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn)) AS retained_wal_bytes
    FROM slots
)
SELECT json_build_object(
    'primary', CASE WHEN NOT pg_is_in_recovery() THEN
        inet_server_addr()::text || '/' || extract(epoch FROM pg_postmaster_start_time())::text END,
    'updated_at', :'observed_at'::timestamptz,
    'free_bytes', :'free_bytes'::bigint,
    'archive_free_bytes', :'archive_free_bytes'::bigint,
    'slots_ok', slots_ok,
    'replica_lag_bytes', replica_lag_bytes,
    'retained_wal_bytes', retained_wal_bytes,
    'archive_ok', current_setting('archive_mode') = 'on'
        AND last_archived_time IS NOT NULL
        AND (last_failed_time IS NULL OR last_archived_time > last_failed_time),
    'pending_archive_segments', (SELECT count(*) FROM pg_ls_archive_statusdir() WHERE name LIKE '%.ready')
)
FROM replication CROSS JOIN pg_stat_archiver;
