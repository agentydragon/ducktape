-- +goose Up
SET LOCAL lock_timeout = '5s';

-- Current placement changes independently of the original CreateSession receipt.
ALTER TABLE session ADD COLUMN creation_spec bytea;
-- The queue address follows the Session. Retain terminal receipt provenance.
ALTER TABLE dispatch ADD COLUMN receipt_name varchar, ADD COLUMN receipt_uid uuid,
    ADD CONSTRAINT receipt_address_pair CHECK ((receipt_name IS NULL) = (receipt_uid IS NULL));

-- At most one destination can acquire a particular source generation. The
-- intent survives a lost reply at either remote service.
CREATE TABLE session_handoff (
    session_id varchar NOT NULL REFERENCES session(session_id) ON DELETE CASCADE,
    generation bigint NOT NULL CHECK (generation > 0),
    previous_uid uuid NOT NULL,
    destination_name varchar NOT NULL,
    destination_uid uuid NOT NULL CHECK (destination_uid <> previous_uid),
    seal bytea NOT NULL,
    history_transferred boolean NOT NULL DEFAULT false,
    completed_at timestamptz,
    PRIMARY KEY (session_id, generation)
);
