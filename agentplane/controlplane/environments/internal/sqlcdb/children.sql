-- name: BeginChild :one
WITH reserved AS (
    INSERT INTO environment_child_create (environment_uid,attempt,kind,name)
    SELECT uid,$3,$4,$5 FROM environment_record WHERE environment_record.uid=$1 AND environment_record.resource_version=$2 FOR UPDATE
    ON CONFLICT DO NOTHING RETURNING environment_uid
)
UPDATE environment_record s SET resource_version=GREATEST(next_environment_version(),s.resource_version+1)
FROM reserved WHERE s.uid=reserved.environment_uid RETURNING s.resource_version::text;

-- name: Child :one
SELECT attempt,kind,name FROM environment_child_create WHERE environment_uid=$1;

-- name: EndChild :execrows
DELETE FROM environment_child_create WHERE environment_uid=$1 AND attempt=$2;
