-- +goose Up
-- The 0056 trigger publishes every archive insert into the canonical table.
-- Fence that writer before the parity check and keep the fence through the swap.
-- A hot archive should abort startup cleanly instead of queuing writers indefinitely.
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';
LOCK TABLE sampler_archived_call IN SHARE ROW EXCLUSIVE MODE;

-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (
        SELECT FROM sampler_archived_call a
        LEFT JOIN sampler_tool_call c USING (conversation_id, call_id)
        WHERE (a.encoding, a.source_record) IS DISTINCT FROM (c.encoding, c.source_record)
    ) THEN
        RAISE EXCEPTION 'Cannot retire sampler_archived_call: missing or conflicting tool provenance';
    END IF;
END $$;
-- +goose StatementEnd

DROP TABLE sampler_archived_call;
DROP FUNCTION sampler_index_tool_call();

-- An automatically updatable view preserves INSERT ... ON CONFLICT and reads
-- by a rolling or restarted 0057 writer without maintaining a second index.
CREATE VIEW sampler_archived_call AS
SELECT conversation_id, call_id, encoding, source_record FROM sampler_tool_call;
