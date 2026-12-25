-- name: HasLifecycle :one
SELECT EXISTS (SELECT 1 FROM thread_entity entity
                JOIN thread_checkpoint checkpoint ON checkpoint.thread_id = entity.thread_id
                    AND checkpoint.projection_epoch = entity.projection_epoch
                WHERE entity.thread_id = $1 AND entity.entity_kind = $2 AND entity.pending);
