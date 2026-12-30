-- +goose Up
-- One clock per PR, independent of the retry budget and last settled result.
-- Maintain it for every writer, including older replicas during a roll.
ALTER TABLE github_pull_request ADD COLUMN mergeability_pending_since timestamptz;

-- +goose StatementBegin
CREATE FUNCTION track_mergeability_wait() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.state <> 'OPEN' OR NEW.mergeability <> 'UNKNOWN' THEN
        NEW.mergeability_pending_since := NULL;
    ELSIF TG_OP = 'INSERT' OR OLD.state <> 'OPEN'
        OR (NEW.base_ref, NEW.base_sha, NEW.head_sha) <> (OLD.base_ref, OLD.base_sha, OLD.head_sha) THEN
        NEW.mergeability_pending_since := NEW.observed_at;
    ELSE
        -- NULL here includes an already settled pair that went back to UNKNOWN.
        NEW.mergeability_pending_since := OLD.mergeability_pending_since;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER github_pull_request_mergeability_wait
BEFORE INSERT OR UPDATE OF observed_at ON github_pull_request
FOR EACH ROW EXECUTE FUNCTION track_mergeability_wait();
