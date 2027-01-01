-- +goose Up
-- Old replicas still scan the column as non-null, so fill it when the new writer omits it.
ALTER TABLE environment_volume ALTER COLUMN storage_class DROP NOT NULL;

-- +goose StatementBegin
CREATE FUNCTION fill_volume_storage_class() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    NEW.storage_class := (
        SELECT k.storage_class FROM storage_pool_kubernetes k WHERE k.pool_uid = NEW.pool_uid
    );
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER fill_volume_storage_class
    BEFORE INSERT ON environment_volume
    FOR EACH ROW WHEN (NEW.storage_class IS NULL)
    EXECUTE FUNCTION fill_volume_storage_class();
