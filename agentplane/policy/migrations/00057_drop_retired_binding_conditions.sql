-- +goose Up
-- PolicyService accepts only EnvironmentReady reports, so no reader can refresh or replace these rows.
DELETE FROM policy_binding_condition WHERE type IN ('KubernetesReady', 'SessionMailboxAccessReady');
