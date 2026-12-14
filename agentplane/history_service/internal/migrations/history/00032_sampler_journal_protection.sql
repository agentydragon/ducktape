-- +goose Up
-- A restore keeps the destination identity. A newly initialized History database
-- gets a distinct one even if the same endpoint and service SVID are reused.
CREATE TABLE history_store (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    store_id uuid NOT NULL DEFAULT gen_random_uuid()
);
INSERT INTO history_store DEFAULT VALUES;

ALTER TABLE session_history
    ADD COLUMN protected_through bigint NOT NULL DEFAULT 0,
    ADD CONSTRAINT history_protected_prefix CHECK (protected_through BETWEEN 0 AND last_cursor);

-- Older appenders and the historical settlement job also record a range in
-- the same transaction as each destructive edit. Fence them at that boundary.
-- +goose StatementBegin
CREATE FUNCTION guard_protected_history_range() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    protected bigint;
BEGIN
    SELECT protected_through INTO STRICT protected FROM session_history
        WHERE id = NEW.session_id FOR UPDATE;
    IF NEW.first_cursor <= protected THEN
        RAISE EXCEPTION 'range starts at % inside protected History prefix through %', NEW.first_cursor, protected;
    END IF;
    RETURN NEW;
END $$;
-- +goose StatementEnd

CREATE TRIGGER guard_settled_prefix BEFORE INSERT OR UPDATE ON session_event_settled_range
    FOR EACH ROW EXECUTE FUNCTION guard_protected_history_range();
CREATE TRIGGER guard_removed_prefix BEFORE INSERT OR UPDATE ON session_event_removed_range
    FOR EACH ROW EXECUTE FUNCTION guard_protected_history_range();
