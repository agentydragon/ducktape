-- +goose Up
-- One row per Sandbox in the controller's namespace: today's Kubernetes record, copied whole while the custom
-- resource stays the authority. UIDs are the Sandboxes' own, so a later authority switch keeps them.
CREATE TABLE sandbox_record (
    uid uuid PRIMARY KEY,
    namespace text NOT NULL,
    name text NOT NULL,
    object jsonb NOT NULL,
    -- When this row's object last changed, by the database's clock; the sweep spares rows written after it listed.
    mirrored_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (namespace, name)
);
