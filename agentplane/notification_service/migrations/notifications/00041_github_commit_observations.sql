-- +goose NO TRANSACTION
-- +goose Up
-- Nullable columns and triggers let old and new binaries overlap. Keep payload as the
-- presentation/replay record; project only fields used by comparison, selection and cleanup.
ALTER TABLE github_commit_current
    ADD COLUMN IF NOT EXISTS provider_id bigint,
    ADD COLUMN IF NOT EXISTS check_app_id bigint,
    ADD COLUMN IF NOT EXISTS check_name text,
    ADD COLUMN IF NOT EXISTS check_status text,
    ADD COLUMN IF NOT EXISTS check_conclusion text,
    ADD COLUMN IF NOT EXISTS commit_state text,
    ADD COLUMN IF NOT EXISTS observed_at timestamptz;

ALTER TABLE github_commit_event ADD COLUMN IF NOT EXISTS check_status text;

-- Old writers insert/update only payload. This trigger keeps their writes visible to typed readers.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION project_github_commit_current() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.provider_id := NULLIF(NEW.payload->>'id', '')::bigint;
    NEW.observed_at := NULLIF(NEW.payload->>'observedAt', '')::timestamptz;
    IF NEW.event = 'check_run' THEN
        NEW.check_app_id := COALESCE(
            NULLIF(NEW.payload->>'appId', '')::bigint,
            NULLIF(NEW.payload->>'checkAppId', '')::bigint
        );
        NEW.check_name := NEW.payload->>'name';
        NEW.check_status := NEW.payload->>'status';
        NEW.check_conclusion := NEW.payload->>'conclusion';
        NEW.commit_state := NULL;
    ELSE
        NEW.check_app_id := NULL;
        NEW.check_name := NULL;
        NEW.check_status := NULL;
        NEW.check_conclusion := NULL;
        NEW.commit_state := COALESCE(NEW.payload->>'state', NEW.payload->>'status');
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'github_commit_current'::regclass
            AND tgname = 'github_commit_current_project_payload' AND NOT tgisinternal) THEN
        CREATE TRIGGER github_commit_current_project_payload
            BEFORE INSERT OR UPDATE OF event, payload ON github_commit_current
            FOR EACH ROW EXECUTE FUNCTION project_github_commit_current();
    END IF;
END
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION project_github_commit_event() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.event = 'check_run' THEN
        NEW.check_status := NEW.payload->>'status';
    ELSE
        NEW.check_status := NULL;
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_trigger WHERE tgrelid = 'github_commit_event'::regclass
            AND tgname = 'github_commit_event_project_payload' AND NOT tgisinternal) THEN
        CREATE TRIGGER github_commit_event_project_payload
            BEFORE INSERT OR UPDATE OF event, payload ON github_commit_event
            FOR EACH ROW EXECUTE FUNCTION project_github_commit_event();
    END IF;
END
$$;
-- +goose StatementEnd

-- Backfill in resumable 500-row transactions. Trigger installation precedes the first batch,
-- so writes by overlapping old binaries are projected and need no separate catch-up window.
-- +goose StatementBegin
DO $$
DECLARE
    last_current github_commit_current%ROWTYPE;
    have_current_key boolean := false;
    current_batch tid[];
    last_event_sequence bigint := 0;
    event_batch bigint[];
    batch_size integer;
BEGIN
    IF EXISTS (SELECT 1 FROM github_commit_current
        WHERE payload->>'id' IS NULL OR payload->>'observedAt' IS NULL) THEN
        RAISE EXCEPTION 'Cannot project GitHub commit current rows with missing id or observedAt';
    END IF;
    IF EXISTS (SELECT 1 FROM github_commit_event
        WHERE event = 'check_run' AND payload->>'status' IS NULL) THEN
        RAISE EXCEPTION 'Cannot project GitHub check-run events with missing status';
    END IF;

    LOOP
        current_batch := ARRAY(
            SELECT c.ctid FROM github_commit_current c
            WHERE (c.provider_id IS NULL OR c.observed_at IS NULL
                OR c.event = 'check_run' AND (c.check_name IS NULL OR c.check_status IS NULL)
                OR c.event = 'status' AND c.commit_state IS NULL)
                AND (NOT have_current_key OR
                    (c.app_id, c.installation_id, c.repository_id, c.head_sha, c.event, c.entity_key) >
                    (last_current.app_id, last_current.installation_id, last_current.repository_id,
                        last_current.head_sha, last_current.event, last_current.entity_key))
            ORDER BY c.app_id, c.installation_id, c.repository_id, c.head_sha, c.event, c.entity_key
            LIMIT 500 FOR UPDATE
        );
        EXIT WHEN cardinality(current_batch) = 0;
        SELECT c.* INTO last_current FROM github_commit_current c
            WHERE c.ctid = ANY(current_batch)
            ORDER BY c.app_id DESC, c.installation_id DESC, c.repository_id DESC, c.head_sha DESC, c.event DESC, c.entity_key DESC
            LIMIT 1;
        UPDATE github_commit_current SET payload = payload
            WHERE ctid = ANY(current_batch);
        GET DIAGNOSTICS batch_size = ROW_COUNT;
        IF batch_size = 0 THEN
            RAISE EXCEPTION 'GitHub commit current projection backfill made no progress';
        END IF;
        have_current_key := true;
        COMMIT;
    END LOOP;

    LOOP
        event_batch := ARRAY(SELECT sequence FROM github_commit_event
            WHERE sequence > last_event_sequence AND event = 'check_run' AND check_status IS NULL
            ORDER BY sequence LIMIT 500 FOR UPDATE);
        EXIT WHEN cardinality(event_batch) = 0;
        last_event_sequence := event_batch[cardinality(event_batch)];
        UPDATE github_commit_event SET payload = payload
            WHERE sequence = ANY(event_batch);
        GET DIAGNOSTICS batch_size = ROW_COUNT;
        IF batch_size = 0 THEN
            RAISE EXCEPTION 'GitHub check-run event projection backfill made no progress';
        END IF;
        COMMIT;
    END LOOP;

    IF EXISTS (SELECT 1 FROM github_commit_current
        WHERE provider_id IS NULL OR observed_at IS NULL
            OR event = 'check_run' AND (check_name IS NULL OR check_status IS NULL)
            OR event = 'status' AND commit_state IS NULL) THEN
        RAISE EXCEPTION 'GitHub commit current projection is incomplete after backfill';
    END IF;
    IF EXISTS (SELECT 1 FROM github_commit_event WHERE event = 'check_run' AND check_status IS NULL) THEN
        RAISE EXCEPTION 'GitHub check-run event projection is incomplete after backfill';
    END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER IF EXISTS github_commit_event_project_payload ON github_commit_event;
DROP FUNCTION IF EXISTS project_github_commit_event();
DROP TRIGGER IF EXISTS github_commit_current_project_payload ON github_commit_current;
DROP FUNCTION IF EXISTS project_github_commit_current();
ALTER TABLE github_commit_event DROP COLUMN IF EXISTS check_status;
ALTER TABLE github_commit_current
    DROP COLUMN IF EXISTS provider_id,
    DROP COLUMN IF EXISTS check_app_id,
    DROP COLUMN IF EXISTS check_name,
    DROP COLUMN IF EXISTS check_status,
    DROP COLUMN IF EXISTS check_conclusion,
    DROP COLUMN IF EXISTS commit_state,
    DROP COLUMN IF EXISTS observed_at;
