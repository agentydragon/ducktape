SET LOCAL lock_timeout = '5s';

DO $$
DECLARE
    version bigint := (SELECT max(version_id) FROM environments_goose_version WHERE is_applied);
BEGIN
    IF version = 0 THEN
        CREATE TABLE sandbox_record (
            uid uuid PRIMARY KEY,
            namespace text NOT NULL,
            name text NOT NULL,
            object json NOT NULL,
            resource_version numeric NOT NULL,
            UNIQUE (namespace, name)
        );

        -- New writes take the next sequence value or the previous row version plus one, whichever is higher.
        CREATE SEQUENCE sandbox_record_version AS bigint;

        -- Template names can be reused. The UID identifies the incarnation a caller read.
        CREATE TABLE environment_template (
            name text PRIMARY KEY CHECK (char_length(name) BETWEEN 1 AND 253),
            uid uuid NOT NULL UNIQUE,
            -- The `SandboxTemplateSpec` (agentplane/sandboxes/api) as JSON.
            spec json NOT NULL
        );

        -- A keyed create's key outlives its template, so a retry never claims a later template of the same name.
        CREATE TABLE environment_template_create_key (
            name text NOT NULL,
            caller text NOT NULL,
            key text CHECK (char_length(key) BETWEEN 1 AND 200),
            -- Digest of the created spec: a retry must ask for the same template.
            digest text NOT NULL,
            template_uid uuid NOT NULL
        );
    ELSIF version NOT IN (5, 6, 7) OR to_regclass('sandbox_record_version') IS NULL THEN
        RAISE EXCEPTION 'expected an empty database or Environments v5–7 with its record sequence, found version %', version;
    END IF;

    IF version = 5 THEN
        ALTER TABLE sandbox_record ALTER COLUMN object TYPE json USING object::json;
        ALTER TABLE environment_template ALTER COLUMN spec TYPE json USING spec::json;
    END IF;

    -- Keep text keys writable for older replicas. Version 7 already has byte keys.
    IF version IN (5, 6) THEN
        ALTER TABLE environment_template_create_key
            DROP CONSTRAINT environment_template_create_key_pkey,
            ALTER COLUMN key DROP NOT NULL;
    END IF;
    IF version < 7 THEN
        ALTER TABLE environment_template_create_key
            ADD COLUMN key_bytes bytea,
            ADD CHECK (num_nonnulls(key, key_bytes) = 1),
            ADD CHECK (octet_length(key_bytes) BETWEEN 1 AND 800 AND position(decode('00', 'hex') in key_bytes) > 0),
            ADD UNIQUE NULLS NOT DISTINCT (name, caller, key, key_bytes);
    END IF;
END;
$$;

LOCK TABLE environment_template IN SHARE MODE;
ALTER TABLE sandbox_record ADD COLUMN template_uid uuid;
