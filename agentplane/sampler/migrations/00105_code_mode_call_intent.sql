-- +goose Up

CREATE TABLE code_mode_call_intent (
    session_id text NOT NULL,
    cell_id text NOT NULL,
    seq bigint NOT NULL,
    intent_id uuid NOT NULL UNIQUE REFERENCES sampler_intent(id),
    PRIMARY KEY (session_id, cell_id, seq),
    FOREIGN KEY (session_id, cell_id, seq) REFERENCES code_mode_cell_event(session_id, cell_id, seq)
        ON DELETE CASCADE
);
