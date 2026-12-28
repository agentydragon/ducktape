-- name: DraftTargetIDs :many
SELECT DISTINCT target_id::text FROM draft_revision WHERE operator_issuer=$1 AND operator_subject=$2
    AND body ~ '[^[:space:]]';

-- name: ListDrafts :many
SELECT revision_id, body, updated_at
FROM draft_revision WHERE draft_revision.target_id=$1 AND draft_revision.operator_issuer=$2
AND draft_revision.operator_subject=$3 AND body IS NOT NULL ORDER BY updated_at DESC, revision_id;

-- name: RetireDraft :execrows
UPDATE draft_revision SET body=NULL WHERE target_id=$1 AND operator_issuer=$2
AND operator_subject=$3 AND revision_id=$4 AND body IS NOT NULL;

-- name: InsertDraft :execrows
INSERT INTO draft_revision
(target_id, operator_issuer, operator_subject, revision_id, body)
SELECT $1,$2,$3,$4,$5 WHERE draft_replay($1,$2,$3,$4) IS NULL
ON CONFLICT DO NOTHING;

-- name: DraftRangeUsed :one
SELECT EXISTS (
    SELECT 1 FROM draft_revision WHERE draft_revision.target_id=sqlc.arg(target_id)
    AND draft_revision.operator_issuer=sqlc.arg(operator_issuer)
        AND draft_revision.operator_subject=sqlc.arg(operator_subject)
    AND draft_revision.revision_id >= sqlc.arg(first_revision)
    AND draft_revision.revision_id < sqlc.arg(last_revision)
    UNION ALL
    SELECT 1 FROM draft_replay WHERE draft_replay.target_id=sqlc.arg(target_id)
    AND draft_replay.operator_issuer=sqlc.arg(operator_issuer)
        AND draft_replay.operator_subject=sqlc.arg(operator_subject)
    AND writer=substring(uuid_send(sqlc.arg(first_revision)) FOR 12)
        AND retired && int8range(draft_ordinal(sqlc.arg(first_revision)), draft_ordinal(sqlc.arg(last_revision)))
);

-- name: DraftSeparated :one
SELECT COALESCE((SELECT separated FROM draft_revision WHERE draft_revision.target_id=$1
AND draft_revision.operator_issuer=$2 AND draft_revision.operator_subject=$3
    AND draft_revision.revision_id=$4),
draft_replay($1,$2,$3,$4))::boolean;

-- name: SeparateDraft :one
UPDATE draft_revision SET separated=$6 WHERE draft_revision.target_id=$1
AND draft_revision.operator_issuer=$2 AND draft_revision.operator_subject=$3
    AND draft_revision.revision_id=$4
AND (draft_replay($1,$2,$3,$5) IS NOT NULL OR EXISTS (
    SELECT 1 FROM draft_revision WHERE draft_revision.target_id=$1 AND draft_revision.operator_issuer=$2
    AND draft_revision.operator_subject=$3 AND draft_revision.revision_id=$5
)) RETURNING separated;

-- name: SaveReplay :exec
INSERT INTO draft_replay AS r
(target_id, operator_issuer, operator_subject, writer, retired, separated)
VALUES (sqlc.arg(target_id),sqlc.arg(operator_issuer),sqlc.arg(operator_subject),substring(uuid_send(sqlc.arg(first_revision)) FOR 12),
    int8multirange(int8range(draft_ordinal(sqlc.arg(first_revision)), draft_ordinal(sqlc.arg(last_revision)))),
    CASE WHEN sqlc.arg(separated)::boolean THEN int8multirange(int8range(draft_ordinal(sqlc.arg(first_revision)),
    draft_ordinal(sqlc.arg(first_revision)), '[]'))
        ELSE '{}'::int8multirange END)
ON CONFLICT (target_id, operator_issuer, operator_subject, writer) DO UPDATE
    SET retired = r.retired + excluded.retired, separated = r.separated + excluded.separated;
