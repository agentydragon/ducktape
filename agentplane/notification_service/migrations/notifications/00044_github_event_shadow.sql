-- +goose Up
-- A successful worker checkpoint projects the effective filters. NULL means
-- unknown (keep the candidate), while an empty array means no CI events.
ALTER TABLE subscription ADD COLUMN github_ci_events text[];

-- +goose Down
ALTER TABLE subscription DROP COLUMN github_ci_events;
