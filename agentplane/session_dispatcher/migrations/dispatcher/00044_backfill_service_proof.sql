-- +goose NO TRANSACTION
-- +goose Up
-- DISABLE TRIGGER takes a writer-excluding lock until commit. Disable only
-- the watch trigger, and restore it in the same transaction as each batch.
-- A cancelled batch rolls back both DDL and data. Completed rows are skipped.
-- +goose StatementBegin
DO $$
DECLARE
    positions bigint[];
    session_ids text[];
    first_position bigint := (SELECT min(position) FROM dispatch);
    first_session text := (SELECT min(session_id) FROM session);
BEGIN
    LOOP
        positions := ARRAY(
            SELECT position FROM dispatch WHERE position >= first_position
                AND service_attribution IS NOT NULL AND service_spiffe_id IS NULL
            ORDER BY position LIMIT 500
        );
        EXIT WHEN cardinality(positions) = 0;
        ALTER TABLE dispatch DISABLE TRIGGER dispatch_assign_version;
        UPDATE dispatch SET service_attribution = service_attribution
            WHERE position = ANY(positions) AND service_attribution IS NOT NULL AND service_spiffe_id IS NULL;
        ALTER TABLE dispatch ENABLE TRIGGER dispatch_assign_version;
        COMMIT;
        first_position := positions[cardinality(positions)];
    END LOOP;
    LOOP
        session_ids := ARRAY(
            SELECT session_id FROM session WHERE session_id >= first_session
                AND service_attribution IS NOT NULL AND service_spiffe_id IS NULL
            ORDER BY session_id LIMIT 500
        );
        EXIT WHEN cardinality(session_ids) = 0;
        ALTER TABLE session DISABLE TRIGGER session_watch_write;
        UPDATE session SET service_attribution = service_attribution
            WHERE session_id = ANY(session_ids) AND service_attribution IS NOT NULL AND service_spiffe_id IS NULL;
        ALTER TABLE session ENABLE TRIGGER session_watch_write;
        COMMIT;
        first_session := session_ids[cardinality(session_ids)];
    END LOOP;
END
$$;
-- +goose StatementEnd

ALTER TABLE dispatch VALIDATE CONSTRAINT ck_dispatch_service_proof, VALIDATE CONSTRAINT ck_dispatch_legacy_proof;
ALTER TABLE session VALIDATE CONSTRAINT ck_session_service_proof, VALIDATE CONSTRAINT ck_session_legacy_proof;
