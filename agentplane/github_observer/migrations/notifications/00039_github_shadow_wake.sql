-- +goose Up
-- NULL starts a new observation window. False means only broad wakes since the last drain.
ALTER TABLE subscription ADD COLUMN github_shadow_candidate boolean;
