-- +goose Up
CREATE TABLE session_http_body (
    session_id uuid NOT NULL,
    cursor bigint NOT NULL,
    payload bytea NOT NULL,
    captured_at timestamptz NOT NULL,
    expires_at timestamptz,
    CONSTRAINT session_http_body_expiry_after_capture CHECK (expires_at IS NULL OR expires_at >= captured_at),
    PRIMARY KEY (session_id, cursor),
    CONSTRAINT session_http_body_session_id_fkey FOREIGN KEY (session_id) REFERENCES session_history(id) ON DELETE CASCADE
);

CREATE INDEX ix_session_http_body_expires_at ON session_http_body (expires_at, session_id, cursor)
    WHERE expires_at IS NOT NULL;
