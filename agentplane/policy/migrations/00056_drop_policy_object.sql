-- +goose Up
-- PolicyService keeps its records in the per-kind tables and no replica writes policy_object any more.
DROP TABLE policy_object;
