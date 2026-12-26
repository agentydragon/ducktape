-- +goose Up
-- Include attachment releases from ON DELETE SET NULL and writes by older replicas.
-- +goose StatementBegin
CREATE FUNCTION notify_volume_change() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_TABLE_NAME = 'environment_volume' THEN
        PERFORM pg_notify('environment_volume_changes', NEW.uid::text);
    ELSE
        PERFORM pg_notify('environment_volume_changes', NEW.volume_uid::text);
    END IF;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER volume_change AFTER INSERT OR UPDATE OF sandbox_uid, deleting, retired ON environment_volume
    FOR EACH ROW EXECUTE FUNCTION notify_volume_change();
CREATE TRIGGER volume_claim_change AFTER INSERT ON environment_volume_kubernetes_claim
    FOR EACH ROW EXECUTE FUNCTION notify_volume_change();

-- +goose Down
DROP TRIGGER volume_claim_change ON environment_volume_kubernetes_claim;
DROP TRIGGER volume_change ON environment_volume;
DROP FUNCTION notify_volume_change();
