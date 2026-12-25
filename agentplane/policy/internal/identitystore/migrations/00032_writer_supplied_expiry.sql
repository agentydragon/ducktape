-- +goose Up
-- All deployed writers project expiry and reject retired conditions in Go.
-- Leave the flag until replicas whose generated SQL names it have drained.
DROP TRIGGER policy_binding_project_expiry ON policy_object;
DROP FUNCTION policy_binding_project_expiry();
