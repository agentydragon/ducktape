-- +goose Up
-- `covered` is the highest entry cursor an inbox notice has named to the Session. The notice is an
-- ordinary Dispatcher command; `notice_command_id` and `notice_through` name the latest one, whose
-- delivery state is the dispatch row's.
ALTER TABLE session_mailbox
    ADD COLUMN covered bigint NOT NULL DEFAULT 0 CHECK (covered >= 0),
    ADD COLUMN notice_command_id varchar,
    ADD COLUMN notice_through bigint,
    ADD CONSTRAINT session_mailbox_covered_within_cursor CHECK (covered <= last_cursor),
    ADD CONSTRAINT session_mailbox_notice_shape CHECK (
        (notice_command_id IS NULL) = (notice_through IS NULL)
        AND (notice_through IS NULL OR notice_through <= covered));
