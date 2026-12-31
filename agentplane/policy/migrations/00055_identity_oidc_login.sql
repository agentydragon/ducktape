-- +goose Up
ALTER TABLE identity
    ADD COLUMN oidc_issuer text,
    ADD COLUMN oidc_subject text,
    ADD CONSTRAINT identity_oidc_login_pair
        CHECK ((oidc_issuer IS NULL) = (oidc_subject IS NULL));

CREATE UNIQUE INDEX identity_live_oidc_login
    ON identity (oidc_issuer, oidc_subject) WHERE deleted_at IS NULL;
