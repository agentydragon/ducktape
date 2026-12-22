-- +goose Up
ALTER TABLE sandbox_record
    ADD COLUMN controller_owner text,
    ADD COLUMN controller_until timestamptz,
    ADD CONSTRAINT controller_ownership_pair CHECK ((controller_owner IS NULL) = (controller_until IS NULL));

-- +goose Down
ALTER TABLE sandbox_record DROP COLUMN controller_owner, DROP COLUMN controller_until;
