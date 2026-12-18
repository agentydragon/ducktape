-- +goose Up
-- Switch all callers to the typed column names before moving the write targets.
-- The 0057 trigger still projects both old and new writes during this roll.
SET LOCAL lock_timeout = '250ms';

CREATE VIEW sampler_attempt_writer AS
SELECT id AS intent_id, provider_step_id AS step_id,
    provider_attempt_lease_until AS lease_until, provider_retry_not_before AS retry_not_before,
    provider_result_status AS result_status, provider_has_result_status AS has_result_status,
    provider_failure_class AS failure_class, provider_retry_suppression AS retry_suppression,
    provider_has_retry_suppression AS has_retry_suppression,
    provider_capacity_retry_until AS capacity_retry_until
FROM sampler_intent WHERE provider_step_id IS NOT NULL;

-- Only the current frontier accepts budget grants. Earlier attempts retain the
-- budget they had when superseded, even if a later retry changes the step budget.
CREATE VIEW sampler_budget_writer AS
SELECT i.provider_step_id AS step_id, i.provider_attempt_budget AS budget
FROM sampler_intent i
WHERE i.provider_step_id IS NOT NULL AND NOT EXISTS (
    SELECT FROM sampler_provider_attempt a WHERE a.predecessor_id = i.id
);

ALTER TABLE sampler_provider_attempt ADD COLUMN budget_at_retry smallint;

-- Capture new retries during the roll. The following migration fills only
-- already superseded attempts, outside this DDL transaction.
-- +goose StatementBegin
CREATE FUNCTION sampler_capture_retry_budget() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    UPDATE sampler_provider_attempt a SET budget_at_retry = i.provider_attempt_budget
    FROM sampler_intent i WHERE i.id = NEW.predecessor_id AND a.intent_id = i.id;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER sampler_capture_retry_budget AFTER INSERT ON sampler_provider_attempt
    FOR EACH ROW WHEN (NEW.predecessor_id IS NOT NULL) EXECUTE FUNCTION sampler_capture_retry_budget();
