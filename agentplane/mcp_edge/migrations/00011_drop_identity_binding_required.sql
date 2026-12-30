-- +goose Up
ALTER TABLE external_connection DROP COLUMN identity_binding_required;
