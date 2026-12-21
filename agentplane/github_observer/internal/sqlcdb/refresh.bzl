"""Expand the Observer's shared refresh state machine into static sqlc queries."""

_TABLES = {
    "Access": ("github_repository_access", "app_id installation_id repository_id"),
    "Subject": ("github_subject", "repository_id kind subject_key"),
    "Review": ("github_review_refresh", "app_id installation_id repository_id subject_kind subject_key"),
    "Comment": ("github_comment_refresh", "app_id installation_id repository_id subject_kind subject_key event"),
    "Commit": ("github_commit_refresh", "app_id installation_id repository_id subject_kind subject_key event"),
}

_COMMON = """
-- name: Load{kind}Refresh :one
SELECT generation, last_success_at, error_kind, error, error_since, error_observed_at,
    next_attempt, claim, claim_until, api_wait_since{extra}
FROM {table} WHERE {key}{parent};

-- name: Deadline{kind}Refresh :one
SELECT CASE WHEN claim_until > clock_timestamp() THEN claim_until
    ELSE sqlc.arg(fallback)::timestamptz END::timestamptz
FROM {table} WHERE {key} AND (sqlc.arg(use_fallback)::boolean OR claim_until > clock_timestamp());

-- name: Fail{kind}Refresh :exec
UPDATE {table} SET error_kind=sqlc.arg(failure)::text, error=sqlc.arg(message)::text,
    error_since=sqlc.arg(since)::timestamptz, error_observed_at=sqlc.arg(observed)::timestamptz,
    next_attempt=sqlc.arg(retry_at)::timestamptz{invalidate}
WHERE {key};
"""

_SETTLE = """
-- name: Settle{kind}Refresh :exec
UPDATE {table} SET last_success_at=sqlc.arg(at)::timestamptz, api_wait_since=NULL,
    error_kind=NULL, error=NULL, error_since=NULL, error_observed_at=NULL, next_attempt=NULL
WHERE {key};
"""

_BUDGET = """
-- name: Wait{kind}Refresh{suffix} :one
UPDATE {table} SET claim=NULL, claim_until=least(claim_until,clock_timestamp()),
    {wait}=CASE WHEN {wait} IS NULL OR {wait}<=last_success_at THEN clock_timestamp() ELSE {wait} END
WHERE {key} AND claim=sqlc.arg(holder)::uuid
RETURNING extract(epoch FROM clock_timestamp()-{wait})::float8;

-- name: Admit{kind}Refresh{suffix} :one
UPDATE {table} SET {wait}=NULL WHERE {key} AND claim=sqlc.arg(holder)::uuid
    AND claim_until>clock_timestamp() AND {wait}=sqlc.arg(since)::timestamptz
    AND (last_success_at IS NULL OR last_success_at<{wait})
RETURNING statement_timestamp()::timestamptz;
"""

_GRANT = """, app_api_wait_since, validated_installation_generation, checked_at, valid_until,
    (SELECT i.generation FROM github_installation i
     WHERE i.app_id = github_repository_access.app_id
       AND i.installation_id = github_repository_access.installation_id) AS installation_generation"""

_PARENT = """
    AND (NOT sqlc.arg(require_parent)::boolean OR EXISTS (
        SELECT 1 FROM github_pull_request p WHERE p.repository_id={table}.repository_id
        AND p.number::text={table}.subject_key{head}))"""

def refresh_queries():
    """The access grant has its own success path and an additional app-level API budget."""
    statements = []
    for kind, (table, columns) in _TABLES.items():
        key = " AND ".join(["{0}.{1} = sqlc.arg({1})".format(table, col) for col in columns.split(" ")])
        parent = ""
        if kind in ("Review", "Comment", "Commit"):
            parent = _PARENT.format(table = table, head = " AND p.head_sha != ''" if kind == "Commit" else "")
        access = kind == "Access"
        statements.append(_COMMON.format(
            kind = kind,
            table = table,
            key = key,
            parent = parent,
            extra = _GRANT if access else "",
            invalidate = ", valid_until=NULL, checked_at=sqlc.arg(observed)" if access else "",
        ))
        if not access:
            statements.append(_SETTLE.format(kind = kind, table = table, key = key))
        statements.append(_BUDGET.format(kind = kind, table = table, key = key, wait = "api_wait_since", suffix = ""))
        if access:
            statements.append(_BUDGET.format(kind = kind, table = table, key = key, wait = "app_api_wait_since", suffix = "App"))
    return statements
