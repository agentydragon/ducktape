-- +goose Up
-- A delivery blocker is one enum, so the kind gets a column that SQL can match. The previous image
-- still reads and writes the encoded DeliveryBlocker, which held field 1 alone: no bytes for an
-- unset kind, else 0x08 and the kind as one varint byte. Until the migration that drops the bytes,
-- a trigger derives whichever of the two columns a writer left alone. An empty blocker read as no
-- blocker, so it maps to NULL and the kind column holds only set kinds.
-- +goose StatementBegin
CREATE FUNCTION delivery_blocker_kind_of(blocker bytea) RETURNS integer
    LANGUAGE plpgsql IMMUTABLE
    AS $$
BEGIN
    IF blocker IS NULL OR length(blocker) = 0 THEN
        RETURN NULL;
    END IF;
    IF length(blocker) = 2 AND get_byte(blocker, 0) = 8 AND get_byte(blocker, 1) BETWEEN 1 AND 127 THEN
        RETURN get_byte(blocker, 1);
    END IF;
    RAISE EXCEPTION 'unrecognized delivery blocker encoding %', encode(blocker, 'hex');
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION delivery_blocker_of(kind integer) RETURNS bytea
    LANGUAGE plpgsql IMMUTABLE
    AS $$
BEGIN
    IF kind IS NULL THEN
        RETURN NULL;
    END IF;
    IF kind BETWEEN 1 AND 127 THEN
        RETURN '\x08'::bytea || set_byte('\x00'::bytea, 0, kind);
    END IF;
    RAISE EXCEPTION 'delivery blocker kind % has no one-byte encoding', kind;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION sync_delivery_blocker() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        IF NEW.delivery_blocker_kind IS NOT NULL THEN
            NEW.delivery_blocker := delivery_blocker_of(NEW.delivery_blocker_kind);
        ELSE
            NEW.delivery_blocker_kind := delivery_blocker_kind_of(NEW.delivery_blocker);
        END IF;
    ELSIF NEW.delivery_blocker_kind IS DISTINCT FROM OLD.delivery_blocker_kind THEN
        NEW.delivery_blocker := delivery_blocker_of(NEW.delivery_blocker_kind);
    ELSIF NEW.delivery_blocker IS DISTINCT FROM OLD.delivery_blocker THEN
        NEW.delivery_blocker_kind := delivery_blocker_kind_of(NEW.delivery_blocker);
    END IF;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

ALTER TABLE dispatch_record ADD COLUMN delivery_blocker_kind integer CHECK (delivery_blocker_kind > 0);
ALTER TABLE session_record ADD COLUMN delivery_blocker_kind integer CHECK (delivery_blocker_kind > 0);
UPDATE dispatch_record SET delivery_blocker_kind = delivery_blocker_kind_of(delivery_blocker)
WHERE length(delivery_blocker) > 0;
UPDATE session_record SET delivery_blocker_kind = delivery_blocker_kind_of(delivery_blocker)
WHERE length(delivery_blocker) > 0;
CREATE TRIGGER sync_delivery_blocker BEFORE INSERT OR UPDATE ON dispatch_record
    FOR EACH ROW EXECUTE FUNCTION sync_delivery_blocker();
CREATE TRIGGER sync_delivery_blocker BEFORE INSERT OR UPDATE ON session_record
    FOR EACH ROW EXECUTE FUNCTION sync_delivery_blocker();
