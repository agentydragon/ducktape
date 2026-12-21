-- +goose NO TRANSACTION
-- +goose Up
-- Build without blocking the previous release. A cancelled build can leave
-- an invalid index behind; clean that up on retry.
-- +goose StatementBegin
DO $$
DECLARE
    idx text;
BEGIN
    FOREACH idx IN ARRAY ARRAY['ix_delivery_raw_expiry', 'ix_delivery_json_event', 'ix_delivery_json_match'] LOOP
        IF EXISTS (SELECT FROM pg_index WHERE indexrelid = to_regclass(idx) AND NOT indisvalid) THEN
            EXECUTE format('DROP INDEX %I', idx);
        END IF;
    END LOOP;
END
$$;
-- +goose StatementEnd
CREATE INDEX CONCURRENTLY IF NOT EXISTS ix_delivery_raw_expiry ON github_delivery
    (received_at, position) WHERE raw_body IS NOT NULL;
CREATE INDEX CONCURRENTLY IF NOT EXISTS ix_delivery_json_event ON github_delivery
    (app_id, repository_id, installation_id, event, position) WHERE json_typeof(fact_json) <> 'null';
CREATE INDEX CONCURRENTLY IF NOT EXISTS ix_delivery_json_match ON github_delivery
    (app_id, repository_id, installation_id, position) WHERE json_typeof(fact_json) <> 'null';
