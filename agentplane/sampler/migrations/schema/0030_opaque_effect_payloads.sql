-- +goose Up
ALTER TABLE sampler_intent ADD COLUMN IF NOT EXISTS request_json json, ADD COLUMN IF NOT EXISTS result_json json;
ALTER TABLE sampler_interrupt ADD COLUMN IF NOT EXISTS result_json json;

-- Old samplers still use request.kind and SQL NULL in result to schedule and fence
-- effects. Keep a compatible projection during the roll. The raw columns and the
-- journal hold the full value, including when it cannot be represented in jsonb.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION sampler_effect_compat(payload json, metadata jsonb) RETURNS jsonb
LANGUAGE plpgsql IMMUTABLE STRICT AS $$
BEGIN
    RETURN payload::jsonb;
EXCEPTION WHEN SQLSTATE '22P05' OR invalid_text_representation OR numeric_value_out_of_range THEN
    RETURN metadata || '{"payload_in_json_column":true}'::jsonb;
END;
$$;
-- +goose StatementEnd
