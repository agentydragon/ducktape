-- name: GetHistoricalSession :one
SELECT * FROM historical_session WHERE session_id = $1;

-- name: InsertArchivedHistoricalSession :one
INSERT INTO historical_session (session_id, archived) VALUES ($1, true) RETURNING *;

-- name: SetHistoricalSessionArchived :one
UPDATE historical_session SET archived = $2 WHERE session_id = $1 RETURNING *;

-- name: ListHistoricalSessions :many
SELECT * FROM historical_session WHERE session_id > sqlc.arg(after) ORDER BY session_id LIMIT sqlc.arg(row_limit);

-- name: HistoricalSessionsAfter :many
SELECT * FROM historical_session WHERE version > $1 ORDER BY version LIMIT 100;

-- name: HistoricalSessionWatchVersion :one
SELECT version FROM historical_session_watch_version WHERE singleton;
