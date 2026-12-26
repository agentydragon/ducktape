-- +goose Up
-- Writers fill `record` (an identitystore `records.proto` message) beside `object`. Nothing reads
-- it until every replica writes it and a later migration fills the rows written before.
ALTER TABLE policy_object ADD COLUMN record bytea;
