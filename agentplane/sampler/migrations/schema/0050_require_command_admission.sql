-- +goose Up
-- Fail closed on a pre-backfill restore. Only the original journal can supply missing metadata.
ALTER TABLE sampler_command
    DROP CONSTRAINT sampler_command_admission_metadata_check,
    ALTER COLUMN admission_origin_source_id SET NOT NULL,
    ALTER COLUMN admission_event_at_seconds SET NOT NULL,
    ALTER COLUMN admission_event_at_nanos SET NOT NULL,
    ADD CONSTRAINT sampler_command_admission_valid CHECK (
        admission > 0
        AND admission_origin_source_id <> ''
        -- Inclusive protobuf Timestamp bounds (years 0001 through 9999).
        AND admission_event_at_seconds BETWEEN -62135596800 AND 253402300799
        AND admission_event_at_nanos BETWEEN 0 AND 999999999
    );
