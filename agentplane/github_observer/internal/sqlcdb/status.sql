-- name: SubscriptionStatus :one
SELECT github_app_id, github_installation_id, github_repository_id, github_subject_kind, github_subject_key
FROM subscription WHERE id = $1;
