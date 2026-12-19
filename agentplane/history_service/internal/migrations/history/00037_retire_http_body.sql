-- +goose Up
-- The final inline scan and rollback checks precede this release. Refuse
-- to discard any detached payload, including one written during startup.
SET LOCAL lock_timeout = '250ms';
LOCK TABLE session_http_body IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM session_http_body) THEN
        RAISE EXCEPTION 'session_http_body still contains detached HTTP bodies';
    END IF;
END $$;
-- +goose StatementEnd
DROP TABLE session_http_body;
