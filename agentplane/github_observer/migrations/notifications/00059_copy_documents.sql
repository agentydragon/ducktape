-- +goose NO TRANSACTION
-- +goose Up
-- Run under the observer writer hold. NULL marks unfinished rows. Use a
-- partial index so retries and later batches needn't scan the copied prefix.
-- +goose StatementBegin
DO $$
DECLARE
    target text;
    pending text;
    assignments text;
    copied bigint;
BEGIN
    FOREACH target IN ARRAY ARRAY[
        'github_delivery', 'github_commit_current', 'github_commit_event',
        'github_commit_subscription_snapshot', 'github_pr_state_current',
        'github_pr_state_event', 'github_pr_state_subscription_snapshot',
        'github_mergeability_event'
    ] LOOP
        pending := 'payload_json IS NULL';
        assignments := 'payload_json = payload::json';
        IF target = 'github_delivery' THEN
            -- Old JSONB bodies have already lost their original formatting.
            -- Preserve the digest and never resurrect an expired body.
            pending := 'fact_json IS NULL OR (payload IS NOT NULL AND raw_body IS NULL)';
            assignments := 'fact_json = coalesce(fact_json, fact::json),
                raw_body = coalesce(raw_body, convert_to(payload::text, ''UTF8''))';
        ELSIF target = 'github_commit_current' THEN
            pending := 'payload_json IS NULL OR (check_name IS NOT NULL AND check_name_bytes IS NULL)';
            assignments := 'payload_json = coalesce(payload_json, payload::json),
                check_name_bytes = coalesce(check_name_bytes, convert_to(check_name, ''UTF8''))';
        END IF;

        EXECUTE format('CREATE INDEX IF NOT EXISTS %I ON %I ((1)) WHERE %s',
            target || '_copy_pending', target, pending);
        COMMIT;
        LOOP
            EXECUTE format('WITH batch AS MATERIALIZED (
                SELECT ctid FROM %I WHERE %s LIMIT 500
            ) UPDATE %I t SET %s FROM batch b WHERE t.ctid = b.ctid',
                target, pending, target, assignments);
            GET DIAGNOSTICS copied = ROW_COUNT;
            COMMIT;
            EXIT WHEN copied = 0;
        END LOOP;
    END LOOP;
END
$$;
-- +goose StatementEnd

-- Build replacements outside the final lock window.
CREATE INDEX IF NOT EXISTS ix_delivery_new_body ON github_delivery (received_at, position)
    WHERE raw_body IS NOT NULL;
CREATE INDEX IF NOT EXISTS ix_delivery_new_event ON github_delivery
    (app_id, repository_id, installation_id, event, position) WHERE json_typeof(fact_json) <> 'null';
CREATE INDEX IF NOT EXISTS ix_delivery_new_match ON github_delivery
    (app_id, repository_id, installation_id, position) WHERE json_typeof(fact_json) <> 'null';
