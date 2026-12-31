-- +goose Up
ALTER TABLE identity
    ADD COLUMN operator_issuer text,
    ADD COLUMN operator_subject text,
    ADD CONSTRAINT identity_operator_login_pair
        CHECK ((operator_issuer IS NULL) = (operator_subject IS NULL));

CREATE UNIQUE INDEX identity_live_operator_login
    ON identity (operator_issuer, operator_subject) WHERE deleted_at IS NULL;
