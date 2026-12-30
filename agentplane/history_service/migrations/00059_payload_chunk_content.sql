-- +goose Up
-- `content` holds a chunk's text as UTF-8 bytes, so U+0000 needs no JSON escape. Readers take it over `text`; the
-- `payload_chunk_content` background migration fills it on older rows.
ALTER TABLE session_view_payload_chunk ADD COLUMN content bytea;

-- Fills `content` on rows from writers that set only `text`. Text cannot hold U+0000, so the JSON string's body is
-- split at its `\u0000` escapes and each run decodes on its own. Raw U+0001 never occurs in JSON text, so it marks
-- the real escapes: scanning left to right, each `\\` or `\u0000` match starts at an escape's backslash.
-- +goose StatementBegin
CREATE FUNCTION session_view_payload_chunk_content() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    SELECT string_agg(convert_to(('"' || replace(run, chr(1) || '\', '\\') || '"')::json #>> '{}', 'UTF8'), '\x00'::bytea ORDER BY n)
        INTO NEW.content
        FROM string_to_table(
            regexp_replace(substr(NEW.text::text, 2, length(NEW.text::text) - 2), '\\(\\|u0000)', chr(1) || '\1', 'g'),
            chr(1) || 'u0000'
        ) WITH ORDINALITY AS runs(run, n);
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER session_view_payload_chunk_content BEFORE INSERT ON session_view_payload_chunk
    FOR EACH ROW WHEN (NEW.content IS NULL) EXECUTE FUNCTION session_view_payload_chunk_content();
