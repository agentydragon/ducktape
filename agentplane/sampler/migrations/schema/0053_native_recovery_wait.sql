-- +goose Up
ALTER TABLE sampler_session ADD COLUMN native_recovery_waiting_since timestamptz;
CREATE INDEX sampler_session_waiting_native_recovery ON sampler_session (native_recovery_waiting_since)
    WHERE awaiting_native_recovery_turn;

ALTER TABLE sampler_native_recovery_totals ADD COLUMN repeated_recoveries bigint NOT NULL DEFAULT 0;

-- Older binaries already write the waiting marker. Timestamp its transitions
-- here so they open and close waits correctly during a roll. Waits that were
-- already open have unknown age until they close.
-- +goose StatementBegin
CREATE FUNCTION sampler_stamp_native_recovery_wait() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.native_recovery_waiting_since := CASE WHEN NEW.awaiting_native_recovery_turn THEN statement_timestamp() END;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER sampler_stamp_native_recovery_wait
    BEFORE UPDATE OF awaiting_native_recovery_turn ON sampler_session
    FOR EACH ROW WHEN (OLD.awaiting_native_recovery_turn IS DISTINCT FROM NEW.awaiting_native_recovery_turn)
    EXECUTE FUNCTION sampler_stamp_native_recovery_wait();
