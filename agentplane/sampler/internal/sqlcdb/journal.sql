-- Keep the aggregate queue depths beside each pending Session's checkpoint cursor. The event head may be
-- stored as an ordinary row or inside a bounded packed block.
-- name: ExportBacklog :many
WITH pending AS (
    SELECT ss.id, GREATEST(ss.cursor - COALESCE(cp.cursor, 0), 0)::bigint AS depth,
        (COALESCE(cp.cursor, 0) + 1)::bigint AS next_seq
    FROM sampler_session ss
    LEFT JOIN sampler_export_checkpoint cp ON cp.session_id = ss.id AND cp.destination = sqlc.arg(destination)::text
    WHERE ss.cursor > COALESCE(cp.cursor, 0)
)
SELECT p.depth, p.next_seq,
    COALESCE(head.first_seq, 0)::bigint AS first_seq,
    COALESCE(head.last_seq, 0)::bigint AS last_seq,
    head.payload
FROM pending p
LEFT JOIN LATERAL (
    SELECT e.sequence AS first_seq, e.sequence AS last_seq, e.entry AS payload
    FROM sampler_event e WHERE e.session_id = p.id AND e.sequence = p.next_seq
    UNION ALL
    SELECT b.first_sequence, b.last_sequence, b.payload
    FROM sampler_event_block b WHERE b.session_id = p.id
        AND b.first_sequence BETWEEN p.next_seq - sqlc.arg(block_lookback)::bigint AND p.next_seq
        AND b.last_sequence >= p.next_seq
    LIMIT 1
) head ON true;

-- name: PendingExportSessions :many
SELECT ss.id, GREATEST(ss.cursor - COALESCE(cp.cursor, 0), 0)::bigint AS entries,
    (CASE WHEN cp.cursor > 0 AND NOT ss.blocked THEN COALESCE(ss.active_turn, '') ELSE '' END)::text AS coalesce_turn
FROM sampler_session ss
LEFT JOIN sampler_export_checkpoint cp ON cp.session_id = ss.id AND cp.destination = sqlc.arg(destination)::text
WHERE ss.id > sqlc.arg(after)::text AND (cp.cursor IS NULL OR cp.cursor < ss.cursor
    OR (sqlc.arg(reconcile)::bool AND EXISTS (SELECT 1 FROM sampler_journal_protection p WHERE p.session_id = ss.id AND p.reclaimed_through > 0)))
ORDER BY ss.id LIMIT sqlc.arg(row_limit);

-- name: JournalProtectionDestination :one
SELECT destination FROM sampler_journal_protection WHERE session_id = $1;

-- name: JournalProtectionState :one
SELECT ss.configuration, ss.source_id, ss.cursor, COALESCE(cp.cursor, 0)::bigint AS checkpoint,
    p.destination, p.store_id, p.writer_service_uri, p.binding,
    COALESCE(p.verified_through, 0)::bigint AS verified_through, COALESCE(p.reclaimed_through, 0)::bigint AS reclaimed_through
FROM sampler_session ss
LEFT JOIN sampler_journal_protection p ON p.session_id = ss.id
LEFT JOIN sampler_export_checkpoint cp ON cp.session_id = ss.id AND cp.destination = sqlc.arg(destination)::text
WHERE ss.id = sqlc.arg(session_id);

-- name: JournalBounds :one
SELECT COALESCE(p.reclaimed_through, 0)::bigint AS floor, s.cursor
FROM sampler_session s LEFT JOIN sampler_journal_protection p ON p.session_id = s.id
WHERE s.id = $1;

-- Replay must find any stored APB block intersecting [first, last]. The lower bound on first_sequence
-- (earliest) keeps the block lookup on the primary key.
-- name: JournalFrames :many
SELECT e.sequence::bigint AS first_sequence, e.sequence::bigint AS last_sequence, e.entry AS payload, false AS is_block
FROM sampler_event e WHERE e.session_id = sqlc.arg(session_id)::text AND e.sequence BETWEEN sqlc.arg(first)::bigint AND sqlc.arg(last)::bigint
UNION ALL
SELECT b.first_sequence::bigint, b.last_sequence::bigint, b.payload, true
FROM sampler_event_block b WHERE b.session_id = sqlc.arg(session_id)::text
    AND b.first_sequence BETWEEN sqlc.arg(earliest)::bigint AND sqlc.arg(last)::bigint AND b.last_sequence >= sqlc.arg(first)::bigint
ORDER BY 1;

-- Bound transfer even when an ordinary row predates the current size limits. Read block and standalone
-- metadata together so overlaps cannot pass.
-- name: JournalProofSources :many
WITH storage AS (
    SELECT e.sequence AS first_sequence, e.sequence AS last_sequence, e.entry AS payload, FALSE AS is_block
    FROM sampler_event e WHERE e.session_id = sqlc.arg(session_id)::text AND e.sequence BETWEEN sqlc.arg(first)::bigint AND sqlc.arg(last)::bigint
    UNION ALL
    SELECT b.first_sequence, b.last_sequence, b.payload, TRUE
    FROM sampler_event_block b WHERE b.session_id = sqlc.arg(session_id)::text
        AND b.first_sequence BETWEEN sqlc.arg(earliest)::bigint AND sqlc.arg(last)::bigint AND b.last_sequence >= sqlc.arg(first)::bigint
), sized AS (
    SELECT storage.first_sequence, storage.last_sequence, storage.payload, storage.is_block,
        sum(octet_length(storage.payload)) OVER (ORDER BY storage.first_sequence, storage.last_sequence, storage.is_block ROWS UNBOUNDED PRECEDING) AS bytes
    FROM storage
)
SELECT sized.first_sequence::bigint AS first_sequence, sized.last_sequence::bigint AS last_sequence,
    (CASE WHEN sized.bytes <= sqlc.arg(max_bytes)::bigint THEN sized.payload END)::bytea AS payload, sized.is_block::bool AS is_block
FROM sized ORDER BY sized.first_sequence, sized.last_sequence, sized.is_block;

-- name: NextJournalStorage :one
WITH next_storage AS (
    (SELECT e.sequence AS first_sequence, e.sequence AS last_sequence, e.entry AS payload, FALSE AS is_block
     FROM sampler_event e WHERE e.session_id = sqlc.arg(session_id)::text AND e.sequence BETWEEN sqlc.arg(first)::bigint AND sqlc.arg(last)::bigint
     ORDER BY e.sequence LIMIT 1)
    UNION ALL
    (SELECT b.first_sequence, b.last_sequence, b.payload, TRUE FROM sampler_event_block b
     WHERE b.session_id = sqlc.arg(session_id)::text
        AND b.first_sequence BETWEEN sqlc.arg(earliest)::bigint AND sqlc.arg(last)::bigint AND b.last_sequence >= sqlc.arg(first)::bigint
     ORDER BY b.first_sequence LIMIT 1)
)
SELECT next_storage.first_sequence::bigint AS first_sequence, next_storage.last_sequence::bigint AS last_sequence,
    (CASE WHEN octet_length(next_storage.payload) <= sqlc.arg(max_bytes)::bigint THEN next_storage.payload END)::bytea AS payload,
    next_storage.is_block::bool AS is_block, octet_length(next_storage.payload)::bigint AS stored_bytes
FROM next_storage ORDER BY next_storage.first_sequence LIMIT 1;

-- Fetch payloads only when the combined tail might seal. The pending run uses part of the entry and byte
-- targets. A gap or possibly compressed persisted row requires packing even below the remaining targets.
-- name: LiveJournalTail :many
WITH tail AS (
    SELECT e.sequence, e.entry, octet_length(e.entry) AS stored_bytes FROM sampler_event e
    WHERE e.session_id = sqlc.arg(session_id)::text AND e.sequence BETWEEN sqlc.arg(earliest)::bigint AND sqlc.arg(through)::bigint
    ORDER BY e.sequence DESC LIMIT sqlc.arg(max_entries)::bigint
), summary AS (
    SELECT count(*) AS entry_count, min(tail.sequence) AS first_sequence, max(tail.sequence) AS last_sequence,
        sum(tail.stored_bytes + 4) AS framed_bytes,
        COALESCE(bool_and(CASE
            WHEN tail.stored_bytes >= sqlc.arg(gzip_threshold)::bigint THEN FALSE
            ELSE substring(tail.entry FROM 1 FOR octet_length(sqlc.arg(gzip_header)::bytea)) <> sqlc.arg(gzip_header)::bytea
        END), TRUE) AS known_small_raw
    FROM tail
), guard AS (
    SELECT CASE WHEN summary.entry_count = 0 THEN TRUE ELSE
        summary.entry_count < sqlc.arg(remaining_entries)::bigint
        AND summary.last_sequence = sqlc.arg(through)::bigint
        AND summary.last_sequence::bigint - summary.first_sequence::bigint + 1 = summary.entry_count
        AND summary.framed_bytes < sqlc.arg(remaining_bytes)::bigint
        AND summary.known_small_raw
    END AS skip_payload
    FROM summary
), bounded AS (
    SELECT tail.sequence, tail.entry, tail.stored_bytes, row_number() OVER (ORDER BY tail.sequence DESC) AS ordinal,
        sum(tail.stored_bytes) OVER (ORDER BY tail.sequence DESC ROWS UNBOUNDED PRECEDING) AS cumulative_bytes
    FROM tail
)
SELECT bounded.sequence::bigint AS sequence,
    (CASE WHEN bounded.cumulative_bytes <= sqlc.arg(max_bytes)::bigint THEN bounded.entry END)::bytea AS entry
FROM bounded
WHERE NOT (SELECT guard.skip_payload FROM guard)
    AND (bounded.cumulative_bytes <= sqlc.arg(max_bytes)::bigint OR bounded.ordinal = 1
        OR bounded.cumulative_bytes - bounded.stored_bytes < sqlc.arg(max_bytes)::bigint)
ORDER BY bounded.sequence;

-- name: InsertJournalBlock :exec
INSERT INTO sampler_event_block (session_id, first_sequence, last_sequence, payload)
VALUES (sqlc.arg(session_id), sqlc.arg(first_sequence), sqlc.arg(last_sequence), sqlc.arg(payload));

-- name: SealJournalBlock :execrows
WITH installed AS (
    INSERT INTO sampler_event_block (session_id, first_sequence, last_sequence, payload)
    VALUES (sqlc.arg(session_id), sqlc.arg(first_sequence), sqlc.arg(last_sequence), sqlc.arg(payload))
    RETURNING session_id, first_sequence
)
DELETE FROM sampler_event e USING installed b
WHERE e.session_id = b.session_id AND e.sequence BETWEEN b.first_sequence AND sqlc.arg(prior_last)::bigint;

-- name: ExportCheckpointForShare :one
SELECT cursor FROM sampler_export_checkpoint WHERE session_id = sqlc.arg(session_id) AND destination = sqlc.arg(destination) FOR SHARE;

-- name: InsertJournalProtection :exec
INSERT INTO sampler_journal_protection (session_id, destination, store_id, verified_through, writer_service_uri, binding)
VALUES (sqlc.arg(session_id), sqlc.arg(destination), sqlc.arg(store_id), 0, sqlc.arg(writer_service_uri), sqlc.arg(binding));

-- name: SetJournalVerifiedThrough :exec
UPDATE sampler_journal_protection SET verified_through = sqlc.arg(verified_through) WHERE session_id = sqlc.arg(session_id);

-- name: ReplaceJournalBlockPayload :execrows
UPDATE sampler_event_block SET payload = sqlc.arg(replacement)
WHERE session_id = sqlc.arg(session_id) AND first_sequence = sqlc.arg(first_sequence) AND last_sequence = sqlc.arg(last_sequence)
    AND payload = sqlc.arg(previous);

-- name: ReplaceJournalEvent :execrows
UPDATE sampler_event SET entry = sqlc.arg(replacement)
WHERE session_id = sqlc.arg(session_id) AND sequence = sqlc.arg(sequence) AND entry = sqlc.arg(previous);

-- name: AdvanceJournalReclaim :one
UPDATE sampler_journal_protection SET reclaimed_through = sqlc.arg(reclaimed_through)
WHERE session_id = sqlc.arg(session_id) AND reclaimed_through = sqlc.arg(previous_reclaimed) AND verified_through = sqlc.arg(verified_through)
RETURNING reclaimed_through;

-- notify publishes only on the first cursor write of a transaction; pg_notify runs only when the CASE selects it.
-- name: PublishJournalCursor :exec
UPDATE sampler_session SET cursor = sqlc.arg(cursor)::integer WHERE id = sqlc.arg(session_id)
RETURNING CASE WHEN sqlc.arg(notify)::bool THEN pg_notify('central_sampler_outbox', '') END;

-- name: InsertJournalEvent :exec
INSERT INTO sampler_event (session_id, sequence, entry) VALUES (sqlc.arg(session_id), sqlc.arg(through)::bigint + 1, sqlc.arg(entry));

-- name: InsertJournalEvents :exec
INSERT INTO sampler_event (session_id, sequence, entry)
SELECT sqlc.arg(session_id), sqlc.arg(through)::bigint + batch.ordinal, batch.entry
FROM unnest(sqlc.arg(entries)::bytea[]) WITH ORDINALITY AS batch(entry, ordinal);

-- name: AppendJournalEventAndPublish :exec
WITH appended AS (
    INSERT INTO sampler_event (session_id, sequence, entry) VALUES (sqlc.arg(session_id), sqlc.arg(through)::bigint + 1, sqlc.arg(entry))
)
UPDATE sampler_session SET cursor = sqlc.arg(cursor)::integer WHERE id = sqlc.arg(session_id)
RETURNING CASE WHEN sqlc.arg(notify)::bool THEN pg_notify('central_sampler_outbox', '') END;

-- name: AppendJournalEventsAndPublish :exec
WITH appended AS (
    INSERT INTO sampler_event (session_id, sequence, entry)
    SELECT sqlc.arg(session_id), sqlc.arg(through)::bigint + batch.ordinal, batch.entry
    FROM unnest(sqlc.arg(entries)::bytea[]) WITH ORDINALITY AS batch(entry, ordinal)
)
UPDATE sampler_session SET cursor = sqlc.arg(cursor)::integer WHERE id = sqlc.arg(session_id)
RETURNING CASE WHEN sqlc.arg(notify)::bool THEN pg_notify('central_sampler_outbox', '') END;

-- name: ExportCheckpoint :one
SELECT cursor FROM sampler_export_checkpoint WHERE session_id = sqlc.arg(session_id) AND destination = sqlc.arg(destination);

-- name: CommitExportCheckpoint :exec
INSERT INTO sampler_export_checkpoint (session_id, destination, cursor) VALUES (sqlc.arg(session_id), sqlc.arg(destination), sqlc.arg(cursor))
ON CONFLICT (session_id, destination) DO UPDATE SET cursor = GREATEST(sampler_export_checkpoint.cursor, EXCLUDED.cursor);

-- name: JournalInventory :many
-- One row per Session ('session', floor in reclaimed_through), then its retained rows and blocks.
SELECT COALESCE(s.service_spiffe_id, s.account_uid)::text AS owner, s.id AS session_id, 'session'::text AS kind,
    0::integer AS first_sequence, s.cursor AS last_sequence, NULL::bytea AS payload, COALESCE(p.reclaimed_through, 0)::integer AS floor
FROM sampler_session s LEFT JOIN sampler_journal_protection p ON p.session_id = s.id
UNION ALL
SELECT COALESCE(s.service_spiffe_id, s.account_uid)::text, s.id, 'row', e.sequence, e.sequence, e.entry, 0
FROM sampler_session s JOIN sampler_event e ON e.session_id = s.id
UNION ALL
SELECT COALESCE(s.service_spiffe_id, s.account_uid)::text, s.id, 'block', b.first_sequence, b.last_sequence, b.payload, 0
FROM sampler_session s JOIN sampler_event_block b ON b.session_id = s.id
ORDER BY 1, 2, 4;

-- name: JournalBlockCrosses :one
SELECT EXISTS (SELECT 1 FROM sampler_event_block
    WHERE session_id = sqlc.arg(session_id) AND first_sequence BETWEEN sqlc.arg(earliest)::integer AND sqlc.arg(through)::integer
        AND last_sequence > sqlc.arg(through)::integer);

-- name: AuditLocalMetadata :many
SELECT 'row'::text AS storage, e.sequence AS first_sequence, e.sequence AS last_sequence, octet_length(e.entry)::bigint AS stored_bytes
FROM sampler_event e
WHERE e.session_id = sqlc.arg(session_id) AND e.sequence > sqlc.arg(after)::integer AND e.sequence <= sqlc.arg(through)::integer
UNION ALL
SELECT 'block'::text, b.first_sequence, b.last_sequence, octet_length(b.payload)::bigint
FROM sampler_event_block b
WHERE b.session_id = sqlc.arg(session_id) AND b.first_sequence > sqlc.arg(after)::integer AND b.first_sequence <= sqlc.arg(through)::integer
ORDER BY first_sequence LIMIT sqlc.arg(row_limit);

-- name: AuditLocalPayloads :many
SELECT e.sequence AS first_sequence, e.entry AS payload FROM sampler_event e
WHERE e.session_id = sqlc.arg(session_id) AND e.sequence = ANY(sqlc.arg(row_sequences)::integer[])
UNION ALL
SELECT b.first_sequence, b.payload FROM sampler_event_block b
WHERE b.session_id = sqlc.arg(session_id) AND b.first_sequence = ANY(sqlc.arg(block_sequences)::integer[]);
