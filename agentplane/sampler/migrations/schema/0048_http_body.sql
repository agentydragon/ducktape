-- +goose Up
-- A body and its journal reference commit together. The journal can be packed
-- into blocks while the body is still pending delivery to this destination.
CREATE TABLE sampler_http_body (
    session_id varchar NOT NULL REFERENCES sampler_session(id) ON DELETE CASCADE,
    sequence integer NOT NULL,
    destination text NOT NULL,
    queued_at timestamptz NOT NULL DEFAULT statement_timestamp(),
    payload bytea NOT NULL,
    PRIMARY KEY (session_id, sequence)
);
