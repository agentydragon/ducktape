-- +goose Up
-- The final inline scan and rollback checks precede this release. Refuse
-- to discard any detached payload, including one written during startup.
SET LOCAL lock_timeout = '250ms';
LOCK TABLE sampler_http_body IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT FROM sampler_http_body) THEN
        RAISE EXCEPTION 'sampler_http_body still contains detached HTTP bodies';
    END IF;
END $$;
-- +goose StatementEnd
DROP TABLE sampler_http_body;
