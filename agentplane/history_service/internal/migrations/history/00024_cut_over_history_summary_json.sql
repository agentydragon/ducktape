-- +goose Up
-- Older projectors assign jsonb parameters to the same named columns.
LOCK TABLE thread_history_summary IN ACCESS EXCLUSIVE MODE;
DROP TRIGGER history_summary_mirror_json ON thread_history_summary;
ALTER TABLE thread_history_summary RENAME COLUMN attached TO attached_jsonb;
ALTER TABLE thread_history_summary RENAME COLUMN attached_json TO attached;
ALTER TABLE thread_history_summary RENAME COLUMN "end" TO end_jsonb;
ALTER TABLE thread_history_summary RENAME COLUMN end_json TO "end";

-- +goose Down
-- A downgrade fails atomically if a live document cannot convert to jsonb.
LOCK TABLE thread_history_summary IN ACCESS EXCLUSIVE MODE;
UPDATE thread_history_summary SET attached_jsonb = attached::jsonb, end_jsonb = "end"::jsonb;
ALTER TABLE thread_history_summary RENAME COLUMN attached TO attached_json;
ALTER TABLE thread_history_summary RENAME COLUMN attached_jsonb TO attached;
ALTER TABLE thread_history_summary RENAME COLUMN "end" TO end_json;
ALTER TABLE thread_history_summary RENAME COLUMN end_jsonb TO "end";
CREATE TRIGGER history_summary_mirror_json BEFORE INSERT OR UPDATE OF attached, "end" ON thread_history_summary
FOR EACH ROW EXECUTE FUNCTION history_summary_mirror_json();
