-- +goose Up
-- The current window moves the cutoff without rewriting any body or journal row.
CREATE INDEX ix_session_http_body_captured_at ON session_http_body (captured_at, session_id, cursor);
