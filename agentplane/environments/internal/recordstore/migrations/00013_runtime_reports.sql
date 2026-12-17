-- +goose Up
-- Ephemeral diagnostics only. A database restart may discard the snapshots.
CREATE UNLOGGED TABLE runtime_report (
    replica_id text PRIMARY KEY,
    generation bigint NOT NULL CHECK (generation > 0),
    received_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    disconnected boolean NOT NULL DEFAULT false,
    snapshot bytea NOT NULL
);

-- +goose Down
DROP TABLE runtime_report;
