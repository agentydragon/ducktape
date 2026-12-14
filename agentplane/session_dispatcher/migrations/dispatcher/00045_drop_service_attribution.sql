-- +goose Up
-- This is the irreversible end of the compatibility window. Before deploying
-- it, remove every supported image that still reads or writes service_attribution.
-- The remaining typed proof columns are the rollback contract.
-- +goose StatementBegin
DO $$
DECLARE
    dispatch_missing bigint;
    dispatch_divergent bigint;
    session_missing bigint;
    session_divergent bigint;
BEGIN
    SELECT count(*) FILTER (WHERE (service_attribution IS NULL) <> (service_spiffe_id IS NULL)),
        count(*) FILTER (WHERE service_attribution IS NOT NULL AND service_spiffe_id IS NOT NULL
            AND service_attribution IS DISTINCT FROM dispatcher_legacy_proof(service_spiffe_id,
                delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id))
    INTO dispatch_missing, dispatch_divergent
    FROM dispatch;

    SELECT count(*) FILTER (WHERE (service_attribution IS NULL) <> (service_spiffe_id IS NULL)),
        count(*) FILTER (WHERE service_attribution IS NOT NULL AND service_spiffe_id IS NOT NULL
            AND service_attribution IS DISTINCT FROM dispatcher_legacy_proof(service_spiffe_id,
                delegated_identity_name, delegated_identity_uid, action_request_id, action_execution_id))
    INTO session_missing, session_divergent
    FROM session;

    IF dispatch_missing + dispatch_divergent + session_missing + session_divergent > 0 THEN
        RAISE EXCEPTION 'Service proof preflight failed: dispatch missing=%, divergent=%; session missing=%, divergent=%',
            dispatch_missing, dispatch_divergent, session_missing, session_divergent;
    END IF;

    IF (
        SELECT count(*) FROM pg_constraint
        WHERE conrelid IN ('dispatch'::regclass, 'session'::regclass)
            AND conname IN ('ck_dispatch_service_proof', 'ck_session_service_proof',
                'ck_dispatch_legacy_proof', 'ck_session_legacy_proof')
            AND contype = 'c' AND convalidated
    ) <> 4 THEN
        RAISE EXCEPTION 'Service proof preflight failed: typed and legacy proof constraints must be validated';
    END IF;
END
$$;
-- +goose StatementEnd

-- The validated equality checks keep concurrent writes aligned during the
-- preflight scan. Acquire both DDL locks afterward with a short bound so a
-- busy writer cannot hold startup indefinitely or form a lock-upgrade cycle.
SET LOCAL lock_timeout = '500ms';
LOCK TABLE dispatch, session IN ACCESS EXCLUSIVE MODE;

DROP TRIGGER dispatch_service_proof ON dispatch;
DROP TRIGGER session_service_proof ON session;

ALTER TABLE dispatch
    DROP CONSTRAINT ck_dispatch_legacy_proof,
    DROP CONSTRAINT ck_dispatch_service_attribution,
    DROP COLUMN service_attribution;

ALTER TABLE session
    DROP CONSTRAINT ck_session_legacy_proof,
    DROP CONSTRAINT ck_session_service_attribution,
    DROP COLUMN service_attribution;

DROP FUNCTION dispatcher_sync_service_proof();
DROP FUNCTION dispatcher_legacy_proof(text, text, uuid, uuid, uuid);
