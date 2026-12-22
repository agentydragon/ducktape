-- name: BeginChild :one
WITH reserved AS (
    INSERT INTO sandbox_child_create (sandbox_uid,attempt,kind,name)
    SELECT uid,$3,$4,$5 FROM sandbox_record WHERE sandbox_record.uid=$1 AND sandbox_record.resource_version=$2 FOR UPDATE
    ON CONFLICT DO NOTHING RETURNING sandbox_uid
)
UPDATE sandbox_record s SET resource_version=GREATEST(nextval('sandbox_record_version'),s.resource_version+1)
FROM reserved WHERE s.uid=reserved.sandbox_uid RETURNING s.resource_version::text;

-- name: Child :one
SELECT attempt,kind,name FROM sandbox_child_create WHERE sandbox_uid=$1;

-- name: EndChild :execrows
DELETE FROM sandbox_child_create WHERE sandbox_uid=$1 AND attempt=$2;
