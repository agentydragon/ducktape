-- name: HasLifecycle :one
SELECT EXISTS (SELECT 1 FROM session_view_entity entity
                JOIN session_view_checkpoint checkpoint ON checkpoint.session_id = entity.session_id
                    AND checkpoint.projection_epoch = entity.projection_epoch
                WHERE entity.session_id = $1 AND entity.entity_kind = $2 AND entity.pending);
