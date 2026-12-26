-- +goose Up
-- Policy Controllers from #27385 on never name `object`; deploy after every replica runs one.
ALTER TABLE policy_object DROP COLUMN object;
