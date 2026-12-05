-- +goose Up
-- The templates Sandboxes start from, by name. Sandboxes name their template; the UID tells one template of a name
-- from a later one of the same name, so an update or delete applies only to the template its caller read.
CREATE TABLE environment_template (
    name text PRIMARY KEY CHECK (char_length(name) BETWEEN 1 AND 253),
    uid uuid NOT NULL UNIQUE,
    -- The `SandboxTemplateSpec` (agentplane/sandboxes/api) as JSON.
    spec jsonb NOT NULL
);

-- A keyed create's key outlives its template, so a retry never claims a later template of the same name.
CREATE TABLE environment_template_create_key (
    name text NOT NULL,
    caller text NOT NULL,
    key text NOT NULL CHECK (char_length(key) BETWEEN 1 AND 200),
    -- Digest of the created spec: a retry must ask for the same template.
    digest text NOT NULL,
    template_uid uuid NOT NULL,
    PRIMARY KEY (name, caller, key)
);
