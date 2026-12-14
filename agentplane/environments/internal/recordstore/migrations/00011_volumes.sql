-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE environment_volume (
    uid uuid PRIMARY KEY CHECK (uid <> '00000000-0000-0000-0000-000000000000'),
    sandbox_uid uuid REFERENCES sandbox_record(uid) ON DELETE SET NULL,
    deleting boolean NOT NULL DEFAULT false,
    CHECK (sandbox_uid IS NULL OR NOT deleting),
    retired boolean NOT NULL DEFAULT false,
    purpose text NOT NULL CHECK (purpose IN ('Workspace', 'HarnessStore')),
    storage_class text NOT NULL CHECK (storage_class <> ''),
    capacity_bytes bigint NOT NULL CHECK (capacity_bytes > 0),
    layout text NOT NULL,
    filesystem text NOT NULL,
    CHECK ((layout = 'DirectoryTree' AND filesystem = '') OR
           (layout IN ('RawDiskImage', 'BlockFilesystem') AND filesystem = 'ext4'))
);

-- A pin records the original claim, even after Kubernetes stops serving it.
CREATE TABLE environment_volume_kubernetes_claim (
    volume_uid uuid PRIMARY KEY REFERENCES environment_volume(uid),
    namespace text NOT NULL CHECK (namespace <> ''),
    name text NOT NULL CHECK (name <> ''),
    claim_uid text NOT NULL UNIQUE CHECK (claim_uid <> '')
);
