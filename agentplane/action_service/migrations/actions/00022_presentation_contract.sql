-- +goose Up
ALTER TABLE action_request
    ADD COLUMN presentation_contract text NOT NULL DEFAULT '',
    ADD COLUMN presentation_binding_id text NOT NULL DEFAULT '',
    ADD CONSTRAINT presentation_binding_matches_contract
        CHECK ((presentation_contract = '') = (presentation_binding_id = ''));

-- +goose Down
ALTER TABLE action_request
    DROP CONSTRAINT presentation_binding_matches_contract,
    DROP COLUMN presentation_binding_id,
    DROP COLUMN presentation_contract;
