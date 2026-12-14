-- +goose Up
SET LOCAL lock_timeout = '5s';

CREATE TABLE environment_volume (
    uid uuid PRIMARY KEY CHECK (uid <> '00000000-0000-0000-0000-000000000000'),
    purpose text NOT NULL CHECK (purpose IN ('Workspace', 'HarnessStore')),
    layout text NOT NULL,
    filesystem text NOT NULL,
    CHECK ((layout = 'DirectoryTree' AND filesystem = '') OR
           (layout IN ('RawDiskImage', 'BlockFilesystem') AND filesystem = 'ext4'))
);

-- A pin records the original claim, even after Kubernetes stops serving it.
CREATE TABLE environment_volume_kubernetes_claim (
    volume_uid uuid PRIMARY KEY REFERENCES environment_volume(uid),
    -- Stable identifier shared with the reader for this Kubernetes cluster.
    cluster_id text NOT NULL CHECK (cluster_id <> ''),
    namespace text NOT NULL CHECK (namespace <> ''),
    name text NOT NULL CHECK (name <> ''),
    claim_uid text NOT NULL CHECK (claim_uid <> ''),
    UNIQUE (cluster_id, claim_uid)
);
