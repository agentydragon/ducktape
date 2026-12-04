-- +goose Up
-- Crossplane declares Identities through the ordinary CreateIdentity and DeleteIdentity, so no record is "declared".
ALTER TABLE identity DROP COLUMN declaration;
