-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Restrict only the reference object. Conditions and schemas may contain
-- escapes that cannot be converted to PostgreSQL text or jsonb.
-- +goose StatementBegin
CREATE FUNCTION policy_uid_ref(ref json) RETURNS boolean
LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT CASE WHEN json_typeof(ref) = 'object' THEN
        (SELECT count(*) = 1 FROM json_object_keys(ref))
        AND json_typeof(ref->'uid') = 'string'
        AND ref->>'uid' ~ '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$'
        AND ref->>'uid' <> '00000000-0000-0000-0000-000000000000'
    ELSE false END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION policy_uid_list(refs json) RETURNS boolean
LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT CASE WHEN json_typeof(refs) = 'array' THEN
        json_array_length(refs) > 0 AND NOT EXISTS (
            SELECT FROM json_array_elements(refs) r WHERE policy_uid_ref(r) IS NOT TRUE
        )
    ELSE false END
$$;
-- +goose StatementEnd

-- PostgreSQL decodes unrelated strings even during path extraction.
-- Mask unrepresentable escapes in a validation copy only. The replacement
-- cannot form a valid UID or field name. Keep the original bytes in storage.
-- +goose StatementBegin
CREATE FUNCTION policy_pin_spec(doc json) RETURNS json
LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT regexp_replace(doc::text, '\\u(0000|[dD][89a-fA-F][0-9a-fA-F]{2})', '\\uFFFD', 'g')::json -> 'spec'
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION policy_binding_pinned(spec json, identity_uid uuid) RETURNS boolean
LANGUAGE sql IMMUTABLE AS $$
    SELECT (
        policy_uid_list(spec #> '{policySetRefs}')
        AND spec #> '{policySets}' IS NULL
        AND spec #> '{policySetUids}' IS NULL
        AND CASE WHEN identity_uid IS NULL THEN
            spec #> '{subject,identity}' IS NULL
            AND spec #>> '{subject,name}' <> ''
            AND spec #>> '{subject,namespace}' <> ''
        ELSE
            policy_uid_ref(spec #> '{subject,identity}')
            AND spec #>> '{subject,identity,uid}' = identity_uid::text
            AND spec #> '{subject,name}' IS NULL
            AND spec #> '{subject,namespace}' IS NULL
        END
    ) IS TRUE
$$;
-- +goose StatementEnd

-- Keep inert historical rows deletable even when their targets disappeared
-- before backfill. All inserts and updates must supply complete pins.
ALTER TABLE policy_object ADD CONSTRAINT policy_binding_pins CHECK (
    CASE WHEN kind = 'PolicyBinding' THEN policy_binding_pinned(policy_pin_spec(object), identity_uid)
         ELSE true END
) NOT VALID;

-- +goose Down
ALTER TABLE policy_object DROP CONSTRAINT policy_binding_pins;
DROP FUNCTION policy_binding_pinned(json, uuid);
DROP FUNCTION policy_pin_spec(json);
DROP FUNCTION policy_uid_list(json);
DROP FUNCTION policy_uid_ref(json);
