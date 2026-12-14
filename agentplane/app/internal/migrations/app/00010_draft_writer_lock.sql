-- +goose Up
-- A coalesced write inserts its tip and reserves the intervening IDs directly
-- in thread_draft_replay. Serialize inserts from that composer, including
-- requests to older App replicas. The existing AFTER INSERT guard rechecks
-- replay state after a contender has waited for the other transaction.
-- +goose StatementBegin
CREATE FUNCTION lock_draft_writer() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('draft-writer/' || left(NEW.revision_id::text, 28), 0));
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER draft_writer_lock BEFORE INSERT ON thread_draft_revision
FOR EACH ROW WHEN (get_byte(uuid_send(NEW.revision_id), 6) >> 4 = 8)
EXECUTE FUNCTION lock_draft_writer();
