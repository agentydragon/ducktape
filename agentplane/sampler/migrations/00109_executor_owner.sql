-- +goose Up

-- Existing native sessions were opened with Session attribution through Gateway.
ALTER TABLE sampler_conversation ADD COLUMN executor_identity_owned boolean NOT NULL DEFAULT false;
