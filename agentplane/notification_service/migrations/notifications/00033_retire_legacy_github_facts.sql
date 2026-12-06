-- +goose Up
-- Keep receipts and raw bodies, but make pre-projection receipts explicitly unmatchable. JSONB null
-- is reserved for that marker; the matcher excludes it. Current writers always insert compact facts.
UPDATE github_delivery SET fact = 'null'::jsonb WHERE fact IS NULL;

ALTER TABLE github_delivery ADD CONSTRAINT github_delivery_fact_present CHECK (fact IS NOT NULL) NOT VALID;
ALTER TABLE github_delivery VALIDATE CONSTRAINT github_delivery_fact_present;
ALTER TABLE github_delivery ALTER COLUMN fact SET NOT NULL;
ALTER TABLE github_delivery DROP CONSTRAINT github_delivery_fact_present;

DROP INDEX ix_github_delivery_unprojected;

-- +goose Down
ALTER TABLE github_delivery ALTER COLUMN fact DROP NOT NULL;
UPDATE github_delivery SET fact = NULL WHERE fact = 'null'::jsonb AND payload IS NOT NULL;
CREATE INDEX ix_github_delivery_unprojected
    ON github_delivery ("position") WHERE fact IS NULL;
