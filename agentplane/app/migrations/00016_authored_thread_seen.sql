-- +goose Up
CREATE TABLE operator_thread_state (
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    thread_id uuid NOT NULL,
    seen_change bigint NOT NULL DEFAULT 0 CHECK (seen_change >= 0),
    title text NOT NULL DEFAULT '',
    title_revision bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (operator_issuer, operator_subject, thread_id)
);

CREATE TABLE authored_thread_title_revision (
    operator_issuer text NOT NULL,
    operator_subject text NOT NULL,
    thread_id uuid NOT NULL,
    revision bigint NOT NULL,
    title text NOT NULL,
    recorded_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (operator_issuer, operator_subject, thread_id, revision),
    FOREIGN KEY (operator_issuer, operator_subject, thread_id)
        REFERENCES operator_thread_state ON DELETE CASCADE
);

-- +goose Down
DROP TABLE authored_thread_title_revision;
DROP TABLE operator_thread_state;
