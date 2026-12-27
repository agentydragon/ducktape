-- +goose Up
CREATE TABLE authored_thread_seen (
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    thread_id uuid NOT NULL,
    seen_change bigint NOT NULL CHECK (seen_change > 0),
    PRIMARY KEY (operator_issuer, operator_subject, thread_id)
);

-- +goose Down
DROP TABLE authored_thread_seen;
