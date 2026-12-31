-- +goose Up

CREATE TABLE code_mode_catalog (
    digest text PRIMARY KEY,
    tools json NOT NULL,
    CHECK (digest = encode(sha256(convert_to(tools::text, 'UTF8')), 'hex'))
);

-- Cell identity and cursors outlive the result payload. An expired row
-- distinguishes a known cell whose result expired from an unknown handle.
CREATE TABLE code_mode_cell (
    session_id text NOT NULL REFERENCES sampler_session(id),
    cell_id text NOT NULL,
    catalog_digest text REFERENCES code_mode_catalog(digest),
    start_proto bytea,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    -- A claim is permanent. Only the lease is renewable: recovery settles a
    -- lost claim, and no supervisor starts that cell again.
    claimed_at timestamptz,
    supervisor_incarnation uuid,
    lease_holder uuid,
    lease_until timestamptz,
    cancel_requested boolean NOT NULL DEFAULT false,
    last_event_seq bigint NOT NULL DEFAULT 0,
    read_event_seq bigint NOT NULL DEFAULT 0,
    unread_output_bytes bigint NOT NULL DEFAULT 0,
    finished_at timestamptz,
    result_collected_at timestamptz,
    result_expired_at timestamptz,
    PRIMARY KEY (session_id, cell_id),
    CHECK ((start_proto IS NULL) = (result_collected_at IS NOT NULL OR result_expired_at IS NOT NULL)),
    CHECK ((catalog_digest IS NULL) = (start_proto IS NULL)),
    CHECK ((claimed_at IS NULL) = (supervisor_incarnation IS NULL)),
    CHECK (lease_holder IS NULL OR
        (claimed_at IS NOT NULL AND lease_until IS NOT NULL AND finished_at IS NULL)),
    CHECK (0 <= read_event_seq AND read_event_seq <= last_event_seq),
    CHECK (unread_output_bytes >= 0),
    CHECK (result_collected_at IS NULL OR finished_at IS NOT NULL),
    CHECK (result_expired_at IS NULL OR (finished_at IS NOT NULL AND result_collected_at IS NULL))
);

CREATE INDEX code_mode_cell_pending ON code_mode_cell (created_at, session_id, cell_id)
    WHERE claimed_at IS NULL AND finished_at IS NULL;
CREATE INDEX code_mode_cell_live ON code_mode_cell (session_id, lease_until)
    WHERE claimed_at IS NOT NULL AND finished_at IS NULL;
CREATE INDEX code_mode_cell_uncollected ON code_mode_cell (session_id, finished_at, cell_id)
    WHERE finished_at IS NOT NULL AND result_collected_at IS NULL AND result_expired_at IS NULL;
CREATE INDEX code_mode_cell_uncollected_age ON code_mode_cell (finished_at, session_id, cell_id)
    WHERE finished_at IS NOT NULL AND result_collected_at IS NULL AND result_expired_at IS NULL;
CREATE INDEX code_mode_cell_catalog ON code_mode_cell (catalog_digest) WHERE catalog_digest IS NOT NULL;

CREATE TABLE code_mode_cell_event (
    session_id text NOT NULL,
    cell_id text NOT NULL,
    seq bigint NOT NULL CHECK (seq > 0),
    -- SQL needs to find unanswered calls without decoding output events.
    kind text NOT NULL CHECK (kind IN ('output', 'yield', 'call', 'finished')),
    event_proto bytea NOT NULL,
    PRIMARY KEY (session_id, cell_id, seq),
    FOREIGN KEY (session_id, cell_id) REFERENCES code_mode_cell(session_id, cell_id)
);

CREATE INDEX code_mode_cell_event_call ON code_mode_cell_event (session_id, cell_id, seq)
    WHERE kind = 'call';
CREATE UNIQUE INDEX code_mode_cell_event_finished ON code_mode_cell_event (session_id, cell_id)
    WHERE kind = 'finished';

CREATE TABLE code_mode_call_result (
    session_id text NOT NULL,
    cell_id text NOT NULL,
    seq bigint NOT NULL,
    result_proto bytea NOT NULL,
    PRIMARY KEY (session_id, cell_id, seq),
    FOREIGN KEY (session_id, cell_id, seq) REFERENCES code_mode_cell_event(session_id, cell_id, seq)
        ON DELETE CASCADE
);

CREATE TABLE code_mode_value (
    session_id text NOT NULL REFERENCES sampler_session(id),
    key text NOT NULL,
    value json NOT NULL,
    PRIMARY KEY (session_id, key)
);

-- +goose StatementBegin
CREATE FUNCTION notify_code_mode() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify(TG_ARGV[0], CASE WHEN TG_ARGV[0] = 'code_mode_cell_input'
        THEN json_build_array(NEW.session_id, NEW.cell_id)::text
        ELSE NEW.session_id
    END);
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- Payloads are hints. Repeated event notifications for the same Session
-- coalesce within one committing transaction.
CREATE TRIGGER code_mode_cell_insert AFTER INSERT ON code_mode_cell
    FOR EACH ROW EXECUTE FUNCTION notify_code_mode('code_mode_cells');
CREATE TRIGGER code_mode_cell_cancel AFTER UPDATE OF cancel_requested ON code_mode_cell
    FOR EACH ROW WHEN (NOT OLD.cancel_requested AND NEW.cancel_requested)
    EXECUTE FUNCTION notify_code_mode('code_mode_cell_input');
CREATE TRIGGER code_mode_cell_event_insert AFTER INSERT ON code_mode_cell_event
    FOR EACH ROW EXECUTE FUNCTION notify_code_mode('code_mode_cell_activity');
CREATE TRIGGER code_mode_call_result_insert AFTER INSERT ON code_mode_call_result
    FOR EACH ROW EXECUTE FUNCTION notify_code_mode('code_mode_cell_input');
