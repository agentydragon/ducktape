-- +goose Up
-- Existing rows and arbitrary tool results remain JSON. For typed RPC replies the
-- bytea is a serialized google.protobuf.Any and the optional field wraps the reply.
ALTER TABLE action_execution
    ADD COLUMN result_proto bytea,
    ADD COLUMN result_field text,
    ADD CONSTRAINT action_execution_one_result CHECK (result IS NULL OR result_proto IS NULL),
    ADD CONSTRAINT action_execution_result_field CHECK (result_field IS NULL OR result_proto IS NOT NULL);
