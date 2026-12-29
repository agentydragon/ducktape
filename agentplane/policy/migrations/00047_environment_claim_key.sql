-- +goose Up
-- Serialize the primary-key rewrite with claim writers. All serving replicas
-- use stored_claim_kind for writes and lookups as of migration 46.
LOCK TABLE identity_claim IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF pg_total_relation_size('identity_claim') > 16 * 1024 * 1024 THEN
        RAISE EXCEPTION 'identity_claim exceeds 16 MiB; use a background migration';
    END IF;
END $$;
-- +goose StatementEnd

ALTER TABLE identity_claim DROP CONSTRAINT identity_claim_owner_kind_check;
UPDATE identity_claim SET owner_kind = 'environment' WHERE owner_kind = 'sandbox';
ALTER TABLE identity_claim ADD CONSTRAINT identity_claim_owner_kind_check
    CHECK (owner_kind IN ('environment', 'session', 'connection'));

CREATE OR REPLACE FUNCTION stored_claim_kind(kind text) RETURNS text
LANGUAGE sql STABLE STRICT
RETURN CASE WHEN kind = 'sandbox' THEN 'environment' ELSE kind END;
