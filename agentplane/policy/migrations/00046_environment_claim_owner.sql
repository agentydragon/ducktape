-- +goose Up
-- The owner kind is part of the primary key. During the rollout all callers
-- must insert, look up and release the same row as pre-rename replicas.
CREATE FUNCTION stored_claim_kind(kind text) RETURNS text
LANGUAGE sql STABLE STRICT
RETURN CASE WHEN kind = 'environment' THEN 'sandbox' ELSE kind END;
