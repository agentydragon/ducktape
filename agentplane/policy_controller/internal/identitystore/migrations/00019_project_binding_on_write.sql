-- +goose Up
SET LOCAL lock_timeout = '5s';
ALTER TABLE policy_object
    DROP CONSTRAINT policy_binding_egress_ready_retired,
    DROP CONSTRAINT policy_binding_actions_ready_retired,
    ADD COLUMN binding_projection_supplied boolean NOT NULL DEFAULT false;

-- Older writers still rely on the trigger to project expiry and guard retired conditions.
-- The flag is consumed by the trigger and never stored as true.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION policy_binding_project_expiry() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    legacy_binding jsonb;
BEGIN
    IF NEW.kind <> 'PolicyBinding' THEN
        NEW.binding_expires_at := NULL;
    ELSIF NOT NEW.binding_projection_supplied THEN
        legacy_binding := NEW.object::jsonb;
        IF jsonb_path_exists(legacy_binding, '$.status.conditions[*] ? (@.type == "EgressReady")') THEN
            RAISE check_violation USING CONSTRAINT = 'policy_binding_egress_ready_retired';
        END IF;
        IF jsonb_path_exists(legacy_binding, '$.status.conditions[*] ? (@.type == "ActionsReady")') THEN
            RAISE check_violation USING CONSTRAINT = 'policy_binding_actions_ready_retired';
        END IF;
        NEW.binding_expires_at := (legacy_binding #>> '{spec,expiresAt}')::timestamptz;
    END IF;
    NEW.binding_projection_supplied := false;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd
