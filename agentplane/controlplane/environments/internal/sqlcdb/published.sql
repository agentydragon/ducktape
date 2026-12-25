-- name: RecordsPublished :one
SELECT (to_regnamespace('environment_records') IS NOT NULL)::boolean;
