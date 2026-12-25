-- +goose Up
-- Older writers replace the spec on every object update. Cascade so a mixed
-- deployment cannot combine fresh columns with stale metadata or volume pins.
CREATE TABLE environment_record_details (
    environment_uid uuid PRIMARY KEY REFERENCES environment_spec ON DELETE CASCADE,
    details_proto bytea NOT NULL
);
