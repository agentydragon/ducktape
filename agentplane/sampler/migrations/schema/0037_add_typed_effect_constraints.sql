-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Install the new constraints without scanning under an exclusive lock.
ALTER TABLE sampler_intent
    ADD CONSTRAINT sampler_intent_effect_input_check
        CHECK (effect_kind IS NOT NULL AND request_json IS NOT NULL) NOT VALID,
    ADD CONSTRAINT sampler_intent_typed_provider_attempt_fields_check CHECK (
        (effect_kind IN ('sampling', 'compaction')
            AND provider_step_id IS NOT NULL
            AND provider_attempt_no IS NOT NULL AND provider_attempt_no > 0
            AND provider_attempt_budget IS NOT NULL AND provider_attempt_budget >= provider_attempt_no
            AND provider_attempt_lease_until IS NOT NULL
            AND ((provider_attempt_no = 1 AND provider_step_id = id AND previous_provider_intent_id IS NULL)
                OR (provider_attempt_no > 1 AND previous_provider_intent_id IS NOT NULL)))
        OR
        (effect_kind NOT IN ('sampling', 'compaction')
            AND provider_step_id IS NULL
            AND provider_attempt_no IS NULL
            AND provider_attempt_budget IS NULL
            AND provider_attempt_lease_until IS NULL
            AND provider_retry_not_before IS NULL
            AND previous_provider_intent_id IS NULL
            AND provider_command_id IS NULL)
    ) NOT VALID;
