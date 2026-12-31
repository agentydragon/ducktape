-- +goose Up
-- The fields of environment_record_details.details_proto move into typed columns. Writers fill both
-- shapes and mark the details they write; readers take a marked or missing details row from the columns.
ALTER TABLE environment_spec
    ADD COLUMN harness_store_uid uuid REFERENCES environment_volume (uid),
    ADD COLUMN workspace_volume_uid uuid REFERENCES environment_volume (uid);

ALTER TABLE environment_lifecycle
    ADD COLUMN operating_mode text CHECK (operating_mode IN ('Running', 'Suspended')),
    ADD COLUMN suspended_by text CHECK (suspended_by IN ('Requested', 'Idle'));

-- The Volume claim each purpose was bound to, as the controller recorded it.
CREATE TABLE environment_volume_binding (
    environment_uid uuid NOT NULL REFERENCES environment_spec (environment_uid) ON DELETE CASCADE,
    purpose text NOT NULL CHECK (purpose IN ('HarnessStore', 'Workspace')),
    claim_name text NOT NULL,
    claim_uid text NOT NULL,
    layout text NOT NULL CHECK (layout IN ('DirectoryTree', 'RawDiskImage', 'BlockFilesystem')),
    filesystem text NOT NULL,
    PRIMARY KEY (environment_uid, purpose)
);

CREATE TABLE environment_condition (
    environment_uid uuid NOT NULL REFERENCES environment_spec (environment_uid) ON DELETE CASCADE,
    position smallint NOT NULL CHECK (position >= 0),
    type text NOT NULL CHECK (type <> ''),
    status text NOT NULL CHECK (status IN ('True', 'False', 'Unknown')),
    observed_generation bigint NOT NULL,
    last_transition_time timestamptz NOT NULL,
    reason text NOT NULL,
    message text NOT NULL,
    PRIMARY KEY (environment_uid, position),
    UNIQUE (environment_uid, type)
);

-- Writers before this migration insert blockers without a position.
ALTER TABLE environment_idle_blocker ADD COLUMN position smallint CHECK (position >= 0);
