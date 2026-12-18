-- +goose Up
-- Keep the 0054 writer interface throughout the roll. The legacy intent and request writes
-- populate the new relations in their existing owner-fenced transaction.
-- Writers lock a conversation FOR UPDATE before touching intents. The model
-- step backfill needs a key-share lock on those rows for its foreign key.
-- Drain row lockers first, while they can still finish writing intents.
-- EXCLUSIVE blocks SELECT FOR UPDATE but permits ordinary readers.
LOCK TABLE sampler_conversation IN EXCLUSIVE MODE;
LOCK TABLE sampler_intent, sampler_model_request IN SHARE ROW EXCLUSIVE MODE;

CREATE TABLE sampler_model_step (
    step_id uuid PRIMARY KEY REFERENCES sampler_intent(id),
    conversation_id uuid NOT NULL REFERENCES sampler_conversation(id),
    command_id varchar,
    kind text NOT NULL CHECK (kind IN ('sampling', 'compaction')),
    budget smallint NOT NULL CHECK (budget > 0),
    UNIQUE (step_id, conversation_id)
);
CREATE INDEX sampler_model_step_command_idx ON sampler_model_step (conversation_id, command_id);

CREATE TABLE sampler_request_recipe (
    step_id uuid NOT NULL REFERENCES sampler_model_step(step_id),
    recipe_id uuid NOT NULL,
    request_json json NOT NULL,
    context_id text REFERENCES sampler_context(id),
    profile_id text NOT NULL REFERENCES sampler_content(id),
    source_context_id text REFERENCES sampler_context(id),
    projection_key text NOT NULL,
    prefix_ids text[] NOT NULL,
    suffix_ids text[] NOT NULL,
    PRIMARY KEY (step_id, recipe_id)
);

CREATE TABLE sampler_provider_attempt (
    intent_id uuid PRIMARY KEY REFERENCES sampler_intent(id),
    step_id uuid NOT NULL,
    conversation_id uuid NOT NULL,
    attempt_no smallint NOT NULL CHECK (attempt_no > 0),
    predecessor_id uuid UNIQUE,
    recipe_id uuid,
    request_position bigint,
    lease_until timestamptz NOT NULL,
    retry_not_before timestamptz,
    result_status text,
    has_result_status boolean,
    failure_class text,
    retry_suppression text,
    has_retry_suppression boolean,
    capacity_retry_until timestamptz,
    UNIQUE (step_id, attempt_no),
    UNIQUE (step_id, intent_id),
    FOREIGN KEY (step_id, conversation_id) REFERENCES sampler_model_step(step_id, conversation_id),
    FOREIGN KEY (step_id, predecessor_id) REFERENCES sampler_provider_attempt(step_id, intent_id),
    FOREIGN KEY (step_id, recipe_id) REFERENCES sampler_request_recipe(step_id, recipe_id),
    CHECK ((recipe_id IS NULL) = (request_position IS NULL)),
    CHECK (
        (attempt_no = 1 AND intent_id = step_id AND predecessor_id IS NULL)
        OR (attempt_no > 1 AND predecessor_id IS NOT NULL)
    )
);
CREATE INDEX sampler_provider_attempt_latest_idx ON sampler_provider_attempt (conversation_id, request_position DESC)
    WHERE request_position IS NOT NULL;

-- Only the frontier can change a step's budget. The older rows retain the budget they had
-- when superseded. Begin with the last attempt's budget, including any drain grant.
INSERT INTO sampler_model_step (step_id, conversation_id, command_id, kind, budget)
SELECT DISTINCT ON (provider_step_id)
    provider_step_id, conversation_id, provider_command_id, effect_kind, provider_attempt_budget
FROM sampler_intent
WHERE provider_step_id IS NOT NULL
ORDER BY provider_step_id, provider_attempt_no DESC;

INSERT INTO sampler_provider_attempt (
    intent_id, step_id, conversation_id, attempt_no, predecessor_id, lease_until, retry_not_before,
    result_status, has_result_status, failure_class, retry_suppression, has_retry_suppression, capacity_retry_until
)
SELECT id, provider_step_id, conversation_id, provider_attempt_no, previous_provider_intent_id,
    provider_attempt_lease_until, provider_retry_not_before, provider_result_status, provider_has_result_status,
    provider_failure_class, provider_retry_suppression, provider_has_retry_suppression, provider_capacity_retry_until
FROM sampler_intent
WHERE provider_step_id IS NOT NULL;

-- The old retry path re-marshaled the predecessor's frozen input. Match consecutive saved
-- inputs within the recorded lineage only. Later host recovery may have stamped suppression
-- on an already superseded attempt, so that mutable flag is not historical preparation evidence.
-- Compare JSON text to preserve opaque escapes. No rendered provider body is read or compared.
CREATE TEMP TABLE sampler_recipe_backfill ON COMMIT DROP AS
SELECT a.intent_id, a.step_id, mr.position,
    max(a.attempt_no) FILTER (WHERE pmr.id IS NULL OR i.request_json::text <> p.request_json::text)
        OVER (PARTITION BY a.step_id ORDER BY a.attempt_no) AS recipe_attempt_no
FROM sampler_provider_attempt a
JOIN sampler_intent i ON i.id = a.intent_id
JOIN sampler_model_request mr ON mr.id = a.intent_id
LEFT JOIN sampler_intent p ON p.id = a.predecessor_id
LEFT JOIN sampler_model_request pmr ON pmr.id = p.id;

INSERT INTO sampler_request_recipe (
    step_id, recipe_id, request_json, context_id, profile_id, source_context_id, projection_key, prefix_ids, suffix_ids
)
SELECT b.step_id, b.intent_id, i.request_json, mr.context_id, mr.profile_id, mr.source_context_id,
    mr.projection_key, mr.prefix_ids, mr.suffix_ids
FROM sampler_recipe_backfill b
JOIN sampler_provider_attempt a ON a.intent_id = b.intent_id AND a.attempt_no = b.recipe_attempt_no
JOIN sampler_intent i ON i.id = b.intent_id
JOIN sampler_model_request mr ON mr.id = b.intent_id;

UPDATE sampler_provider_attempt a
SET recipe_id = first_attempt.intent_id, request_position = b.position
FROM sampler_recipe_backfill b
JOIN sampler_provider_attempt first_attempt
    ON first_attempt.step_id = b.step_id AND first_attempt.attempt_no = b.recipe_attempt_no
WHERE a.intent_id = b.intent_id;

-- +goose StatementBegin
CREATE FUNCTION sampler_project_provider_attempt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.provider_attempt_no = 1 THEN
            INSERT INTO sampler_model_step (step_id, conversation_id, command_id, kind, budget)
            VALUES (NEW.id, NEW.conversation_id, NEW.provider_command_id, NEW.effect_kind, NEW.provider_attempt_budget);
        END IF;
        INSERT INTO sampler_provider_attempt (
            intent_id, step_id, conversation_id, attempt_no, predecessor_id, lease_until, retry_not_before,
            result_status, has_result_status, failure_class, retry_suppression, has_retry_suppression, capacity_retry_until
        ) VALUES (
            NEW.id, NEW.provider_step_id, NEW.conversation_id, NEW.provider_attempt_no, NEW.previous_provider_intent_id,
            NEW.provider_attempt_lease_until, NEW.provider_retry_not_before, NEW.provider_result_status,
            NEW.provider_has_result_status, NEW.provider_failure_class, NEW.provider_retry_suppression,
            NEW.provider_has_retry_suppression, NEW.provider_capacity_retry_until
        );
        RETURN NEW;
    END IF;

    UPDATE sampler_provider_attempt
    SET lease_until = NEW.provider_attempt_lease_until,
        retry_not_before = NEW.provider_retry_not_before,
        result_status = NEW.provider_result_status,
        has_result_status = NEW.provider_has_result_status,
        failure_class = NEW.provider_failure_class,
        retry_suppression = NEW.provider_retry_suppression,
        has_retry_suppression = NEW.provider_has_retry_suppression,
        capacity_retry_until = NEW.provider_capacity_retry_until
    WHERE intent_id = NEW.id;

    IF NEW.provider_attempt_budget <> OLD.provider_attempt_budget THEN
        UPDATE sampler_model_step
        SET budget = NEW.provider_attempt_budget
        WHERE step_id = NEW.provider_step_id AND NOT EXISTS (
            SELECT 1 FROM sampler_provider_attempt WHERE predecessor_id = NEW.id
        );
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER sampler_insert_provider_attempt
    AFTER INSERT ON sampler_intent
    FOR EACH ROW WHEN (NEW.provider_step_id IS NOT NULL)
    EXECUTE FUNCTION sampler_project_provider_attempt();

CREATE TRIGGER sampler_update_provider_attempt
    AFTER UPDATE OF provider_attempt_lease_until, provider_retry_not_before, provider_attempt_budget,
        provider_result_status, provider_has_result_status, provider_failure_class, provider_retry_suppression,
        provider_has_retry_suppression, provider_capacity_retry_until ON sampler_intent
    FOR EACH ROW WHEN (NEW.provider_step_id IS NOT NULL AND ROW(
        NEW.provider_attempt_lease_until, NEW.provider_retry_not_before, NEW.provider_attempt_budget,
        NEW.provider_result_status, NEW.provider_has_result_status, NEW.provider_failure_class, NEW.provider_retry_suppression,
        NEW.provider_has_retry_suppression, NEW.provider_capacity_retry_until
    ) IS DISTINCT FROM ROW(
        OLD.provider_attempt_lease_until, OLD.provider_retry_not_before, OLD.provider_attempt_budget,
        OLD.provider_result_status, OLD.provider_has_result_status, OLD.provider_failure_class, OLD.provider_retry_suppression,
        OLD.provider_has_retry_suppression, OLD.provider_capacity_retry_until
    ))
    EXECUTE FUNCTION sampler_project_provider_attempt();

-- +goose StatementBegin
CREATE FUNCTION sampler_attach_provider_recipe() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    step uuid;
    recipe uuid;
BEGIN
    SELECT a.step_id, CASE WHEN p.retry_suppression IS DISTINCT FROM 'host_loss' THEN p.recipe_id END
    INTO STRICT step, recipe
    FROM sampler_provider_attempt a
    LEFT JOIN sampler_provider_attempt p ON p.intent_id = a.predecessor_id
    WHERE a.intent_id = NEW.id;

    -- A successor of a host-loss frontier is a fresh preparation even if it happens
    -- to render the same bytes. An ordinary successor inherits the predecessor's recipe.
    IF recipe IS NULL THEN
        recipe := NEW.id;
        INSERT INTO sampler_request_recipe (
            step_id, recipe_id, request_json, context_id, profile_id, source_context_id, projection_key, prefix_ids, suffix_ids
        )
        SELECT step, recipe, request_json, NEW.context_id, NEW.profile_id, NEW.source_context_id,
            NEW.projection_key, NEW.prefix_ids, NEW.suffix_ids
        FROM sampler_intent WHERE id = NEW.id;
    END IF;
    UPDATE sampler_provider_attempt SET recipe_id = recipe, request_position = NEW.position WHERE intent_id = NEW.id;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER sampler_attach_provider_recipe
    AFTER INSERT ON sampler_model_request
    FOR EACH ROW EXECUTE FUNCTION sampler_attach_provider_recipe();
