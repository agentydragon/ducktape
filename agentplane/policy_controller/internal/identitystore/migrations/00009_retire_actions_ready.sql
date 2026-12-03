-- +goose Up
-- Serialize with PolicyTransaction, including reports from older serving replicas.
SELECT revision FROM identity_revision FOR UPDATE;

WITH cleaned AS (
    SELECT name, jsonb_agg(condition ORDER BY ordinal)
        FILTER (WHERE condition->>'type' IS DISTINCT FROM 'ActionsReady') AS conditions
    FROM policy_object,
        LATERAL jsonb_array_elements(CASE
            WHEN jsonb_typeof(object #> '{status,conditions}') = 'array' THEN object #> '{status,conditions}'
            ELSE '[]'::jsonb END) WITH ORDINALITY AS entries(condition, ordinal)
    WHERE kind = 'PolicyBinding'
    GROUP BY name
    HAVING bool_or(condition->>'type' = 'ActionsReady')
), bumped AS (
    UPDATE policy_revision SET revision = revision + 1 WHERE EXISTS (SELECT 1 FROM cleaned)
    RETURNING revision
)
UPDATE policy_object
SET revision = bumped.revision,
    object = jsonb_set(object, '{status,conditions}', COALESCE(cleaned.conditions, '[]'::jsonb))
FROM cleaned, bumped
WHERE kind = 'PolicyBinding' AND policy_object.name = cleaned.name;

-- An older Action Service can still report through an old Policy Controller replica; the shared database rejects it.
ALTER TABLE policy_object ADD CONSTRAINT policy_binding_actions_ready_retired CHECK (
    kind <> 'PolicyBinding' OR NOT jsonb_path_exists(object, '$.status.conditions[*] ? (@.type == "ActionsReady")')
);
SELECT pg_notify('policy_changes', '');

-- +goose Down
-- Historical Action policy observations cannot be restored.
ALTER TABLE policy_object DROP CONSTRAINT policy_binding_actions_ready_retired;
