-- +goose Up
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION public.sampler_event_block_set_metadata() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
    DECLARE
        prefix bytea := substring(NEW.payload FROM 1 FOR 8);
    BEGIN
        IF octet_length(prefix) = 8 AND substring(prefix FROM 1 FOR 4) = decode('41504201', 'hex') THEN
            NEW.block_format := 'apb_v1';
            NEW.uncompressed_bytes := (get_byte(prefix, 4)::bigint << 24) + (get_byte(prefix, 5) << 16)
                                    + (get_byte(prefix, 6) << 8) + get_byte(prefix, 7);
        ELSE
            RAISE EXCEPTION 'expected APB v1 event block' USING ERRCODE = '23514';
        END IF;
        RETURN NEW;
    END $$;
-- +goose StatementEnd
