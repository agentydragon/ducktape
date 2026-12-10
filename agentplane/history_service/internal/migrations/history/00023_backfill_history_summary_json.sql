-- +goose Up
UPDATE thread_history_summary SET attached_json = attached::json, end_json = "end"::json
WHERE (attached_json IS NULL AND attached IS NOT NULL) OR (end_json IS NULL AND "end" IS NOT NULL);

-- +goose Down
-- The source documents are unchanged.
SELECT 1;
