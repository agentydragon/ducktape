-- +goose Up
ALTER TABLE sampler_session ADD COLUMN awaiting_native_recovery_turn boolean NOT NULL DEFAULT false;
CREATE INDEX sampler_session_blocked ON sampler_session (blocked) WHERE blocked;

-- Only recovery boundaries and the first successful turn after each recovery
-- episode update this row. Regular turns do not acquire its row lock.
CREATE TABLE sampler_native_recovery_totals (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    recoveries bigint NOT NULL DEFAULT 0,
    abandoned_intents bigint NOT NULL DEFAULT 0,
    abandoned_cells bigint NOT NULL DEFAULT 0,
    abandoned_processes bigint NOT NULL DEFAULT 0,
    successful_turns bigint NOT NULL DEFAULT 0
);
INSERT INTO sampler_native_recovery_totals DEFAULT VALUES;
