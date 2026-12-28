-- +goose Up
-- Keep retired UIDs and caller-scoped create keys reserved across name reuse.
CREATE TABLE storage_pool (
    uid uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL,
    ceiling_bytes bigint CHECK (ceiling_bytes >= 0),
    initial_ceiling_bytes bigint,
    caller text NOT NULL,
    create_key bytea NOT NULL,
    retired boolean NOT NULL DEFAULT false,
    UNIQUE (caller, create_key)
);

CREATE TABLE storage_pool_kubernetes (
    pool_uid uuid PRIMARY KEY REFERENCES storage_pool(uid),
    cluster_name text NOT NULL CHECK (cluster_name <> ''),
    storage_class text NOT NULL CHECK (storage_class <> '')
);
CREATE UNIQUE INDEX storage_pool_live_name ON storage_pool (name) WHERE NOT retired;

-- Old writers still supply a concrete class. Never infer a pool from it.
ALTER TABLE environment_volume ADD COLUMN pool_uid uuid,
    ADD FOREIGN KEY (pool_uid) REFERENCES storage_pool(uid);
CREATE INDEX active_pool_volumes ON environment_volume(pool_uid) WHERE NOT retired AND pool_uid IS NOT NULL;
