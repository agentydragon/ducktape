-- +goose Up
-- Deploy after all Environments replicas have stopped querying the migration reports.
DROP TABLE runtime_report;

-- +goose Down
CREATE UNLOGGED TABLE runtime_report (
    replica_id text PRIMARY KEY,
    generation bigint NOT NULL CHECK (generation > 0),
    received_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    disconnected boolean NOT NULL DEFAULT false,
    snapshot bytea NOT NULL
);
