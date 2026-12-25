-- name: GetHistoricalThread :one
SELECT * FROM historical_thread WHERE session_id = $1;

-- name: InsertArchivedHistoricalThread :one
INSERT INTO historical_thread (session_id, archived) VALUES ($1, true) RETURNING *;

-- name: SetHistoricalThreadArchived :one
UPDATE historical_thread SET archived = $2 WHERE session_id = $1 RETURNING *;

-- name: ListHistoricalThreads :many
SELECT * FROM historical_thread WHERE session_id > sqlc.arg(after) ORDER BY session_id LIMIT sqlc.arg(row_limit);

-- name: HistoricalThreadsAfter :many
SELECT * FROM historical_thread WHERE version > $1 ORDER BY version LIMIT 100;

-- name: HistoricalThreadWatchVersion :one
SELECT version FROM historical_thread_watch_version WHERE singleton;
