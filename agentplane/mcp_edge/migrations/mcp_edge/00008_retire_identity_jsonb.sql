-- +goose Up
-- This migration is safe only after every supported rollback binary uses the typed columns.
LOCK TABLE external_connection, external_connection_grant, connection_enrollment IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM external_connection WHERE bound_caller IS NOT NULL OR legacy_bound_caller IS NOT NULL)
        OR EXISTS (SELECT FROM external_connection_grant WHERE original_caller IS NOT NULL)
        OR EXISTS (SELECT FROM connection_enrollment WHERE caller IS NOT NULL) THEN
        RAISE EXCEPTION 'Cannot retire MCP identity JSONB while legacy consent remains';
    END IF;

    IF EXISTS (SELECT FROM external_connection
        WHERE bound_identity IS DISTINCT FROM mcp_identity_document(bound_identity_name, bound_identity_uid))
        OR EXISTS (SELECT FROM external_connection_grant
        WHERE original_identity IS DISTINCT FROM mcp_identity_document(original_identity_name, original_identity_uid))
        OR EXISTS (SELECT FROM connection_enrollment
        WHERE caller_identity IS DISTINCT FROM mcp_identity_document(caller_identity_name, caller_identity_uid)) THEN
        RAISE EXCEPTION 'Cannot retire MCP identity JSONB while a document differs from its typed reference';
    END IF;

    IF NOT EXISTS (SELECT FROM pg_constraint WHERE conrelid = 'external_connection'::regclass
            AND conname = 'bound_identity_matches_document' AND contype = 'c' AND convalidated)
        OR NOT EXISTS (SELECT FROM pg_constraint WHERE conrelid = 'external_connection_grant'::regclass
            AND conname = 'original_identity_matches_document' AND contype = 'c' AND convalidated)
        OR NOT EXISTS (SELECT FROM pg_constraint WHERE conrelid = 'connection_enrollment'::regclass
            AND conname = 'caller_identity_matches_document' AND contype = 'c' AND convalidated) THEN
        RAISE EXCEPTION 'Cannot retire MCP identity JSONB without validated document equality constraints';
    END IF;

    IF NOT EXISTS (SELECT FROM pg_constraint WHERE conrelid = 'external_connection'::regclass
            AND conname = 'bound_identity_complete' AND contype = 'c' AND convalidated)
        OR NOT EXISTS (SELECT FROM pg_constraint WHERE conrelid = 'external_connection_grant'::regclass
            AND conname = 'original_identity_complete' AND contype = 'c' AND convalidated)
        OR NOT EXISTS (SELECT FROM pg_constraint WHERE conrelid = 'connection_enrollment'::regclass
            AND conname = 'caller_identity_complete' AND contype = 'c' AND convalidated) THEN
        RAISE EXCEPTION 'Cannot retire MCP identity JSONB without validated typed pair constraints';
    END IF;
END
$$;
-- +goose StatementEnd

DROP TRIGGER sync_bound_identity ON external_connection;
DROP TRIGGER sync_original_identity ON external_connection_grant;
DROP TRIGGER sync_caller_identity ON connection_enrollment;

ALTER TABLE external_connection
    DROP CONSTRAINT external_connection_bound_caller_retired,
    DROP CONSTRAINT external_connection_no_legacy_caller,
    DROP CONSTRAINT bound_identity_matches_document,
    DROP COLUMN bound_caller,
    DROP COLUMN legacy_bound_caller,
    DROP COLUMN bound_identity;

ALTER TABLE external_connection_grant
    DROP CONSTRAINT external_connection_grant_no_legacy_caller,
    DROP CONSTRAINT original_identity_matches_document,
    DROP COLUMN original_caller,
    DROP COLUMN original_identity;

ALTER TABLE connection_enrollment
    DROP CONSTRAINT connection_enrollment_no_legacy_caller,
    DROP CONSTRAINT caller_identity_matches_document,
    DROP COLUMN caller,
    DROP COLUMN caller_identity;

DROP FUNCTION sync_bound_identity();
DROP FUNCTION sync_original_identity();
DROP FUNCTION sync_caller_identity();
DROP FUNCTION mcp_identity_document(text, uuid);
