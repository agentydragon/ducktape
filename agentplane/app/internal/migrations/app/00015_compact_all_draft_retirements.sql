-- +goose Up
-- The writer prefix and ordinal together encode all 128 bits of any UUID.
-- Preserve visible IDs: pending edits and submission receipts refer to them.
DROP TRIGGER draft_compaction ON thread_draft_revision;
CREATE TRIGGER draft_compaction AFTER UPDATE OF body ON thread_draft_revision
    FOR EACH ROW WHEN (NEW.body IS NULL)
    EXECUTE FUNCTION compact_draft_revision();

-- Run existing tombstones through the same compactor, including their fork
-- decisions. The trigger removes each row after saving its replay range.
UPDATE thread_draft_revision SET body = NULL WHERE body IS NULL;
