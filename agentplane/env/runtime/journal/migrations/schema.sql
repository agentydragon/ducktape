CREATE TABLE event_entry (
    cursor INTEGER NOT NULL PRIMARY KEY,
    payload BLOB NOT NULL,
    kind INTEGER,
    timestamp_seconds INTEGER,
    timestamp_nanos INTEGER,
    metadata BLOB,
    details BLOB
);
CREATE TABLE command (
    command_id VARCHAR NOT NULL PRIMARY KEY,
    payload BLOB NOT NULL,
    admitted_cursor INTEGER NOT NULL REFERENCES event_entry(cursor),
    dispatch_planned BOOLEAN NOT NULL,
    terminal_cursor INTEGER REFERENCES event_entry(cursor)
);
CREATE INDEX pending_command_admission
    ON command (terminal_cursor, admitted_cursor);
CREATE TABLE turn_boundary (
    turn_id VARCHAR NOT NULL PRIMARY KEY,
    start_cursor INTEGER NOT NULL,
    end_cursor INTEGER,
    status INTEGER
);
CREATE INDEX ix_turn_boundary_start_cursor ON turn_boundary (start_cursor);
CREATE TABLE checkpoint (
    id INTEGER NOT NULL PRIMARY KEY,
    source_id VARCHAR NOT NULL,
    through_cursor INTEGER NOT NULL,
    harness_running BOOLEAN NOT NULL,
    active_turn_id VARCHAR NOT NULL,
    model TEXT,
    reasoning_effort TEXT,
    harness_failure_cursor INTEGER,
    harness_failure_through_cursor INTEGER
);
CREATE TABLE seal (
    id INTEGER NOT NULL PRIMARY KEY,
    cursor INTEGER NOT NULL,
    incarnation_uid VARCHAR NOT NULL
);
CREATE TABLE debug_checkpoint (
    name VARCHAR NOT NULL,
    command_id VARCHAR NOT NULL,
    PRIMARY KEY (name, command_id)
);
CREATE TABLE native_request (
    request_id TEXT NOT NULL PRIMARY KEY CHECK (length(request_id) > 0),
    kind TEXT NOT NULL CHECK (kind IN (
        'claude_submit', 'claude_model_change', 'claude_effort_change', 'codex_turn_start'
    ))
);
CREATE TABLE native_request_command (
    request_id TEXT NOT NULL REFERENCES native_request(request_id),
    command_id TEXT NOT NULL REFERENCES command(command_id),
    PRIMARY KEY (request_id, command_id),
    UNIQUE (command_id)
);
CREATE TABLE harness_failure_backfill (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    through_cursor INTEGER NOT NULL,
    next_cursor INTEGER NOT NULL
);
CREATE INDEX event_entry_kind_cursor ON event_entry(kind, cursor);
