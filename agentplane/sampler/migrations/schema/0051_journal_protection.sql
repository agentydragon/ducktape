-- +goose Up
-- Absence of a row means no verified prefix and a fully local journal. The
-- completed export checkpoint alone does not prove retention of original frames.
CREATE TABLE sampler_journal_protection (
    session_id varchar PRIMARY KEY REFERENCES sampler_session(id),
    destination varchar NOT NULL CHECK (destination <> ''),
    store_id uuid NOT NULL CHECK (store_id <> '00000000-0000-0000-0000-000000000000'),
    verified_through integer NOT NULL,
    reclaimed_through integer NOT NULL DEFAULT 0,
    writer_service_uri text NOT NULL CHECK (writer_service_uri <> ''),
    -- Snapshot of the original SamplerJournalBinding protobuf for this store.
    binding bytea NOT NULL CHECK (octet_length(binding) > 0),
    CHECK (0 <= reclaimed_through AND reclaimed_through <= verified_through)
);
