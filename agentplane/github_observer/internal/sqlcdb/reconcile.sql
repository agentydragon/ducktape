-- name: Subject :one
SELECT state FROM github_pull_request WHERE github_pull_request.repository_id = $1 AND number = $2;

-- name: RepositoryName :one
SELECT full_name FROM github_repository WHERE github_repository.repository_id = $1;

-- name: GrantAccess :exec
INSERT INTO github_repository_access (app_id, installation_id, repository_id, generation) VALUES ($1, $2, $3, 0)
        ON CONFLICT DO NOTHING;

-- name: EnsureInstallation :exec
INSERT INTO github_installation (app_id, installation_id, generation) VALUES ($1, $2, 0) ON CONFLICT DO NOTHING;

-- name: EnsureRepository :exec
INSERT INTO github_repository (repository_id, full_name) VALUES ($1, $2) ON CONFLICT DO NOTHING;

-- name: SubjectGeneration :one
SELECT generation FROM github_subject WHERE github_subject.repository_id = $1 AND github_subject.kind = $2 AND github_subject.subject_key = $3;
