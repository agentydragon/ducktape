# Checking stored data before a cutover

Run each block in its named database on a current replica. Check replay lag and record
the time, serving image and rollback candidates with the results. Treat a timeout or a
missing result as unknown. Recheck after a rollback or a change of writer. See
[cutover tasks](task_dag.md#stored-data-cutovers).

## Environments and Dispatcher (session_dispatcher)

```sql
BEGIN READ ONLY;
SET LOCAL statement_timeout = '10s';
SELECT max(version_id) FROM environment_records.environments_goose_version WHERE is_applied;
SELECT max(version_id) FROM public.runner_gateway_dispatcher_goose_version WHERE is_applied;

SELECT count(*) AS inventory,
       count(*) FILTER (WHERE s.environment_uid IS NULL) AS missing_spec,
       count(*) FILTER (WHERE l.environment_uid IS NULL) AS missing_lifecycle,
       count(c.environment_uid) AS binary_receipts,
       count(*) FILTER (WHERE c.environment_uid IS NULL AND
           r.object #>> '{metadata,annotations,agentplane.allegedly.works/create-intent}'
           IS NOT NULL) AS annotation_only
FROM environment_records.sandbox_record r
LEFT JOIN environment_records.environment_spec s ON s.environment_uid = r.uid
LEFT JOIN environment_records.environment_lifecycle l ON l.environment_uid = r.uid
LEFT JOIN environment_records.environment_create_receipt c ON c.environment_uid = r.uid;
ROLLBACK;
```

An annotation may be unrecognized or lack a caller pin. Do not infer retry rights
from these counts. [Goose 22](../environments/README.md#typed-environment-fields)
checks the decoded request and both pins under the parent lock.

## History (sandbox_service)

```sql
BEGIN READ ONLY;
SET LOCAL statement_timeout = '10s';
SET LOCAL max_parallel_workers_per_gather = 0;
SELECT max(version_id) FROM history_service_goose_version WHERE is_applied;
SELECT name, pass, rows_done, finished_at, last_error IS NOT NULL AS has_error
FROM history_service_background_migration;
SELECT block_format, count(*), count(*) FILTER (WHERE uncompressed_bytes IS NULL) AS missing_size
FROM session_event_block GROUP BY block_format;
ROLLBACK;
```

The worker counts updates. A scan of already classified pages can advance its cursor
with zero updates. Check completion separately from the count of missing metadata.

## Actions (actions)

```sql
BEGIN READ ONLY;
SET LOCAL statement_timeout = '10s';
SELECT max(version_id) FROM action_service_goose_version WHERE is_applied;
SELECT r.action_group, r.action_name, count(e.result) AS json_results,
       count(e.result_proto) AS binary_results,
       max(e.created_at) FILTER (WHERE e.result IS NOT NULL) AS latest_json
FROM action_execution e JOIN action_request r ON r.id = e.request_id
GROUP BY r.action_group, r.action_name ORDER BY 1, 2;
ROLLBACK;
```

Match methods to the historical RPC bindings. Mixed storage identifies candidates;
a method with no calls since the transition may still have typed JSON. Exclude
opaque tool results. Verify replay with the original response type and field selection
before converting any historical reply.

For Threads, run `actions audit-thread-results` with `AGENTPLANE_ACTIONS_DATABASE_URL`
set to the database under review. It streams JSON results from a read-only snapshot
with a one-minute timeout, without starting the service or running migrations.
It checks the original JSON against the binary result reader's output without
executing Actions. Object order and whitespace may differ; values, field names
and presence must match. Output contains only per-method counts. Any `Unverified`
result (including an unknown method) causes a nonzero exit. Compare the totals
with the query above: an empty report means there were no JSON replies to check.

## Other retained data

- App: after migration 15, `SELECT count(*) FROM thread_draft_revision WHERE body IS NULL`
  should return zero. Check that migration 14 removed the packed table with
  `SELECT to_regclass('public.thread_draft_legacy_replay') IS NULL`. Visible drafts
  can retain their original IDs until edited or discarded.
- Policy: after all replicas run the Goose 32 queries, drop `binding_projection_supplied`.
  Check deployed revisions: older generated SQL reads and writes the column.
- GitHub Observer: trace `github_legacy_projection` in triggers and branch and fanout
  queries. Current webhook inputs can still require the function.
