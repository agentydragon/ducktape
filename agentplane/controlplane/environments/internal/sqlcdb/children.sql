-- name: BeginChild :one
WITH reserved AS (
    INSERT INTO environment_child_create (environment_uid,attempt,kind,name)
    SELECT uid,$3,$4,$5 FROM sandbox_record WHERE sandbox_record.uid=$1 AND sandbox_record.resource_version=$2 FOR UPDATE
    ON CONFLICT DO NOTHING RETURNING environment_uid
)
UPDATE sandbox_record s SET resource_version=GREATEST(nextval('sandbox_record_version'),s.resource_version+1)
FROM reserved WHERE s.uid=reserved.environment_uid RETURNING s.resource_version::text;

-- name: Child :one
SELECT attempt,kind,name FROM environment_child_create WHERE environment_uid=$1;

-- name: EndChild :execrows
DELETE FROM environment_child_create WHERE environment_uid=$1 AND attempt=$2;
