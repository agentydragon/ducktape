-- name: EntityEvidence :many
SELECT e.observation_cursor, EXISTS (
                SELECT FROM session_view_native_link n
                WHERE n.session_id = e.session_id AND n.projection_epoch = e.projection_epoch
                    AND n.entity_cursor = e.entity_cursor AND n.observation_cursor = e.observation_cursor)
            FROM session_view_evidence e
            WHERE e.session_id = $1 AND e.projection_epoch = $2 AND e.entity_cursor = $3 AND e.observation_cursor > $4
            ORDER BY e.observation_cursor LIMIT $5;

-- name: HasNativeFrames :one
SELECT true FROM session_view_evidence WHERE session_id = $1 AND projection_epoch = $2 AND entity_cursor = $3 AND observation_cursor = $4;

-- name: NativeFrames :many
SELECT source_sequence FROM session_view_native_link WHERE session_id = $1 AND projection_epoch = $2 AND entity_cursor = $3 AND observation_cursor = $4
                AND source_sequence > $5
            ORDER BY source_sequence LIMIT $6;

-- name: FindEntity :one
SELECT cursor FROM session_view_entity WHERE session_id = $1 AND projection_epoch = $2 AND entity_kind = $3 AND entity_id = $4;
