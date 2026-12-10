-- +goose Up
-- Validate before dropping the legacy schema, with writers still enabled.
ALTER TABLE sampler_intent
    VALIDATE CONSTRAINT sampler_intent_effect_input_check,
    VALIDATE CONSTRAINT sampler_intent_typed_provider_attempt_fields_check;
