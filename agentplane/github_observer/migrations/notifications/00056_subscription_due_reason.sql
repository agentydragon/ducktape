-- +goose Up
-- Why a subscription's next_attempt was set, for worker page metrics. due_reason_at is the next_attempt the
-- reason was written with: a writer that moves next_attempt without them, such as an older replica during a
-- roll, leaves a mismatch that reads as unknown.
ALTER TABLE subscription
    ADD COLUMN due_reason text,
    ADD COLUMN due_reason_at timestamptz;
