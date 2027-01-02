-- +goose Up
-- NULL means the live options are still the creation options. Save them on the first
-- change, even when the updating Dispatcher replica has not rolled forward yet.
ALTER TABLE session_record ADD COLUMN creation_options bytea;

-- +goose StatementBegin
CREATE FUNCTION public.preserve_session_creation_options() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    NEW.creation_options := OLD.options;
    RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER session_preserve_creation_options
BEFORE UPDATE OF options ON public.session_record
FOR EACH ROW
WHEN (OLD.creation_options IS NULL AND OLD.options IS DISTINCT FROM NEW.options)
EXECUTE FUNCTION public.preserve_session_creation_options();
