-- +goose Up
-- github_comment_refresh's constraints carry github_review_refresh's names, which gave some of the latter's a suffix.
-- +goose StatementBegin
DO $$
DECLARE
    item record;
BEGIN
    FOR item IN
        SELECT conrelid::regclass AS relation, conname AS old_name,
            replace(conname, 'github_review_refresh_', 'github_comment_refresh_') AS new_name
        FROM pg_constraint
        WHERE conrelid = 'github_comment_refresh'::regclass AND conname LIKE 'github\_review\_refresh\_%'
        UNION ALL
        SELECT conrelid::regclass, conname, regexp_replace(conname, '1$', '')
        FROM pg_constraint
        WHERE conrelid = 'github_review_refresh'::regclass AND conname LIKE '%\_not\_null1'
    LOOP
        EXECUTE format('ALTER TABLE %s RENAME CONSTRAINT %I TO %I', item.relation, item.old_name, item.new_name);
    END LOOP;
END
$$;
-- +goose StatementEnd

-- Each repeats its table's primary key.
DROP INDEX ix_github_pr_state_subscription_snapshot_page;
DROP INDEX ix_github_commit_subscription_snapshot_page;
