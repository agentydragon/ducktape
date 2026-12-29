-- name: Sessions :many
SELECT session_id, environment_uid::text AS uid, (closed_at IS NOT NULL)::boolean AS closed, spec, creation_spec
FROM public.session_record
WHERE sqlc.narg(after_id)::text IS NULL OR session_id > sqlc.narg(after_id)::text
ORDER BY session_id LIMIT 256;

-- name: Configurations :many
SELECT s.id, s.configuration, (c.id IS NULL)::boolean AS missing, coalesce(c.stopped, false)::boolean AS stopped
FROM public.sampler_session s LEFT JOIN public.sampler_conversation c ON c.id = s.conversation_id
WHERE sqlc.narg(after_id)::text IS NULL OR s.id > sqlc.narg(after_id)::text
ORDER BY s.id LIMIT 256;

-- name: Feeds :many
SELECT id::text AS key, coalesce(environment_uid, '')::text AS uid, feed_state
FROM public.session_history
WHERE sqlc.narg(after_id)::text IS NULL OR id > sqlc.narg(after_id)::text::uuid
ORDER BY id LIMIT 256;

-- name: Summaries :many
SELECT session_id::text AS key, attached
FROM public.session_history_summary
WHERE sqlc.narg(after_id)::text IS NULL OR session_id > sqlc.narg(after_id)::text::uuid
ORDER BY session_id LIMIT 256;
