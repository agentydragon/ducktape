-- The queue is append-only for writers. Claim exactly the rows visible to this
-- transaction, never a high watermark that could skip a later commit.
CREATE TEMP TABLE recipe_batch (step_id uuid PRIMARY KEY) ON COMMIT DROP;
-- Scan the immutable first attempt of each step by the existing (step, attempt)
-- index. The trigger catches new steps even when their UUID sorts behind us.
INSERT INTO recipe_batch
SELECT provider_step_id FROM sampler_intent
WHERE provider_attempt_no = 1 AND provider_step_id IS NOT NULL
    AND provider_step_id >= COALESCE((SELECT after_step FROM sampler_recipe_scan), '00000000-0000-0000-0000-000000000000')
    AND provider_step_id IS DISTINCT FROM (SELECT after_step FROM sampler_recipe_scan)
    AND EXISTS (SELECT FROM sampler_recipe_scan)
ORDER BY provider_step_id LIMIT 256;

DELETE FROM sampler_recipe_scan WHERE NOT EXISTS (SELECT FROM recipe_batch);
UPDATE sampler_recipe_scan SET after_step = (SELECT step_id FROM recipe_batch ORDER BY step_id DESC LIMIT 1);

WITH claimed AS (
    DELETE FROM sampler_recipe_queue
    WHERE seq IN (SELECT seq FROM sampler_recipe_queue ORDER BY seq LIMIT 256)
    RETURNING step_id
)
INSERT INTO recipe_batch SELECT step_id FROM claimed ON CONFLICT DO NOTHING;

-- Materialize bounded key arrays so PostgreSQL can use the step indexes even
-- while the destination tables have no statistics. A semi-join can scan the
-- entire growing table on every batch.
-- Rebuild a whole retry lineage from one snapshot, including its latest budget.
-- A change after this snapshot enqueues another pass in the writer's transaction.
DELETE FROM sampler_provider_attempt WHERE step_id = ANY (ARRAY(SELECT step_id FROM recipe_batch));
DELETE FROM sampler_request_recipe WHERE step_id = ANY (ARRAY(SELECT step_id FROM recipe_batch));
DELETE FROM sampler_model_step WHERE step_id = ANY (ARRAY(SELECT step_id FROM recipe_batch));

-- Capture mutable fields in one statement. READ COMMITTED lets the subsequent
-- FK checks follow concurrent lease renewals without invalidating the snapshot.
-- Only adjacent frozen requests with identical JSON text share a recipe, as
-- in 0057. Keep unfrozen attempts in the lineage without assigning a recipe.
CREATE TEMP TABLE recipe_lineage ON COMMIT DROP AS
SELECT i.id, i.provider_step_id AS step_id, i.conversation_id, i.provider_command_id, i.effect_kind,
    i.provider_attempt_budget, i.provider_attempt_no, i.previous_provider_intent_id,
    i.provider_attempt_lease_until, i.provider_retry_not_before, i.provider_result_status,
    i.provider_has_result_status, i.provider_failure_class, i.provider_retry_suppression,
    i.provider_has_retry_suppression, i.provider_capacity_retry_until, mr.position,
    CASE WHEN mr.id IS NOT NULL THEN max(i.provider_attempt_no) FILTER (
        WHERE mr.id IS NOT NULL AND (pmr.id IS NULL OR i.request_json::text <> p.request_json::text)
    ) OVER (PARTITION BY i.provider_step_id ORDER BY i.provider_attempt_no) END AS recipe_attempt_no
FROM sampler_intent i
LEFT JOIN sampler_model_request mr ON mr.id = i.id
LEFT JOIN sampler_intent p ON p.id = i.previous_provider_intent_id
LEFT JOIN sampler_model_request pmr ON pmr.id = p.id
WHERE i.provider_step_id = ANY (ARRAY(SELECT step_id FROM recipe_batch));
ANALYZE recipe_lineage;

INSERT INTO sampler_model_step (step_id, conversation_id, command_id, kind, budget)
SELECT DISTINCT ON (step_id) step_id, conversation_id, provider_command_id, effect_kind, provider_attempt_budget
FROM recipe_lineage ORDER BY step_id, provider_attempt_no DESC;

INSERT INTO sampler_request_recipe (
    step_id, recipe_id, request_json, context_id, profile_id, source_context_id, projection_key, prefix_ids, suffix_ids
)
SELECT b.step_id, b.id, i.request_json, mr.context_id, mr.profile_id, mr.source_context_id,
    mr.projection_key, mr.prefix_ids, mr.suffix_ids
FROM recipe_lineage b
JOIN sampler_intent i ON i.id = b.id AND i.provider_attempt_no = b.recipe_attempt_no
JOIN sampler_model_request mr ON mr.id = b.id
WHERE i.id = ANY (ARRAY(SELECT id FROM recipe_lineage));

INSERT INTO sampler_provider_attempt (
    intent_id, step_id, conversation_id, attempt_no, predecessor_id, lease_until, retry_not_before,
    result_status, has_result_status, failure_class, retry_suppression, has_retry_suppression, capacity_retry_until,
    recipe_id, request_position
)
SELECT b.id, b.step_id, b.conversation_id, b.provider_attempt_no, b.previous_provider_intent_id,
    b.provider_attempt_lease_until, b.provider_retry_not_before, b.provider_result_status, b.provider_has_result_status,
    b.provider_failure_class, b.provider_retry_suppression, b.provider_has_retry_suppression, b.provider_capacity_retry_until,
    first_attempt.id, b.position
FROM recipe_lineage b
LEFT JOIN recipe_lineage first_attempt
    ON first_attempt.step_id = b.step_id AND first_attempt.provider_attempt_no = b.recipe_attempt_no;
