-- +goose Up
-- The previous binary names both repositories. During the roll its reads still
-- need the second ID, while new workers write only the subject and SHA.
-- +goose StatementBegin
CREATE FUNCTION fill_github_revision_repository() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.head_repository_id <> NEW.repository_id THEN
        RETURN NULL;
    END IF;
    NEW.head_repository_id := NEW.repository_id;
    RETURN NEW;
END $$;
-- +goose StatementEnd
CREATE TRIGGER github_revision_repository
    BEFORE INSERT ON github_subject_revision
    FOR EACH ROW EXECUTE FUNCTION fill_github_revision_repository();

-- Only remove the extra associations and undeliverable creation snapshots.
-- Explicit watches on the contributor's repository keep their own rows.
DELETE FROM github_subject_revision WHERE repository_id <> head_repository_id;
DELETE FROM github_commit_subscription_snapshot AS snapshot USING subscription AS s
WHERE snapshot.subscription_id = s.id AND snapshot.repository_id <> s.github_repository_id;

-- +goose Down
-- Dropping the fill trigger requires the old writer. Removed links are not restored.
DROP TRIGGER github_revision_repository ON github_subject_revision;
DROP FUNCTION fill_github_revision_repository();
