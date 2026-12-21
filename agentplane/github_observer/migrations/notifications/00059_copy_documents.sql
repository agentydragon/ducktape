-- +goose Up
-- Install only. Run CALL github_copy_documents() outside a transaction once
-- every replica writes both formats. Missing destinations mark unfinished work.
-- +goose StatementBegin
CREATE PROCEDURE github_copy_documents() LANGUAGE plpgsql AS $$
DECLARE
    target text;
    pending text;
    assignments text;
    copied bigint;
    unfinished boolean;
    first_block bigint;
    blocks bigint;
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

        -- Scan bounded physical ranges instead of building temporary indexes
        -- or walking a growing prefix of completed rows on each batch.
        -- The range is only a scan hint: CTIDs never cross a transaction.
        first_block := 0;
        blocks := pg_relation_size(target::regclass) / current_setting('block_size')::bigint;
        WHILE first_block < blocks LOOP
            EXECUTE format('WITH batch AS MATERIALIZED (
                SELECT ctid FROM %I
                WHERE ctid >= $1 AND ctid < $2 AND (%s)
                LIMIT 500 FOR UPDATE
            ) UPDATE %I t SET %s FROM batch b WHERE t.ctid = b.ctid',
                target, pending, target, assignments)
            USING format('(%s,0)', first_block)::tid, format('(%s,0)', first_block + 256)::tid;
            GET DIAGNOSTICS copied = ROW_COUNT;
            COMMIT;
            IF copied < 500 THEN
                first_block := first_block + 256;
            END IF;
        END LOOP;

        -- A concurrent update can move an unfinished tuple outside the range.
        -- Don't report success with legacy-only rows; another call is safe.
        EXECUTE format('SELECT EXISTS (SELECT FROM %I WHERE %s)', target, pending) INTO unfinished;
        IF unfinished THEN
            RAISE EXCEPTION 'Incomplete copy in %, check writers and retry', target;
        END IF;
        COMMIT;
    END LOOP;
END
$$;
-- +goose StatementEnd
