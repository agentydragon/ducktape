-- +goose Up
-- Migration 51 made the per-kind tables match policy_object, and every writer since migration 49 keeps both shapes,
-- so the tables can now hold policy_object's keys.

ALTER TABLE policy_set ADD UNIQUE (name);

ALTER TABLE egress_credential ADD UNIQUE (name);

ALTER TABLE policy_binding ADD UNIQUE (name), ADD FOREIGN KEY (identity_uid) REFERENCES identity;
