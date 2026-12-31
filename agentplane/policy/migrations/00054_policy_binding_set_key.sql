-- +goose Up
-- Migration 50 dropped the references to deleted PolicySets, migration 53 rebuilt the tables from the repaired
-- policy_object, and DeletePolicySet refuses a set that a binding still names. So every reference has its set.

ALTER TABLE policy_binding_set ADD FOREIGN KEY (set_uid) REFERENCES policy_set;
