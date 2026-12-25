-- +goose Up
-- One outstanding Kubernetes POST per Sandbox. A lost response must be
-- resolved before releasing volume reservations, even after a leader change.
CREATE TABLE sandbox_child_create (
    sandbox_uid uuid PRIMARY KEY REFERENCES sandbox_record(uid) ON DELETE RESTRICT,
    attempt uuid NOT NULL UNIQUE,
    kind text NOT NULL,
    name text NOT NULL,
    started_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

-- +goose Down
-- Never discard an unresolved operation on rollback.
-- +goose StatementBegin
DO $$
BEGIN
    LOCK TABLE sandbox_child_create IN ACCESS EXCLUSIVE MODE;
    IF EXISTS (SELECT FROM sandbox_child_create) THEN
        RAISE EXCEPTION 'unresolved Sandbox child creates';
    END IF;
    DROP TABLE sandbox_child_create;
END;
$$;
-- +goose StatementEnd
