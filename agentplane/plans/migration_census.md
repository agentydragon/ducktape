# Checking stored data before a cutover

Run each block in its named database on a current replica. Check replay lag and record
the time and active staging images with the results. Treat a timeout or a
missing result as unknown. Recheck after a rollback or a change of writer. See
[cutover tasks](task_dag.md#stored-data-cutovers).

## Environments and Dispatcher (session_dispatcher)

Check schema versions first. For [typed records](../controlplane/environments/README.md#typed-environment-fields)
at Goose 24 or later, include binary details. Expect full coverage after the verification at 26.
A receipt count alone cannot show whether every retryable create has a matching receipt.

```sql
BEGIN READ ONLY;
SET LOCAL statement_timeout = '10s';
SELECT max(version_id) FROM environment_records.environments_goose_version WHERE is_applied;
SELECT max(version_id) FROM public.runner_gateway_dispatcher_goose_version WHERE is_applied;
ROLLBACK;
```

```sql
BEGIN READ ONLY;
SET LOCAL statement_timeout = '10s';
SELECT count(*) AS inventory,
       count(*) FILTER (WHERE s.environment_uid IS NULL) AS missing_spec,
       count(*) FILTER (WHERE l.environment_uid IS NULL) AS missing_lifecycle,
       count(*) FILTER (WHERE d.environment_uid IS NULL) AS missing_details,
       count(c.environment_uid) AS binary_receipts
FROM environment_records.sandbox_record r
LEFT JOIN environment_records.environment_spec s ON s.environment_uid = r.uid
LEFT JOIN environment_records.environment_lifecycle l ON l.environment_uid = r.uid
LEFT JOIN environment_records.environment_record_details d ON d.environment_uid = r.uid
LEFT JOIN environment_records.environment_create_receipt c ON c.environment_uid = r.uid;
ROLLBACK;
```

**Only for Goose 20–27.** Check remaining create annotations while the old column exists.
Expect none after 23. At 27 typed-only writes can leave JSON null. Verify receipts separately.
Goose 28 drops the column.

```sql
BEGIN READ ONLY;
SET LOCAL statement_timeout = '10s';
SELECT count(*) AS remaining_annotations,
       count(*) FILTER (WHERE c.environment_uid IS NULL) AS annotation_only
FROM environment_records.sandbox_record r
LEFT JOIN environment_records.environment_create_receipt c ON c.environment_uid = r.uid
WHERE r.object #> '{metadata,annotations,agentplane.allegedly.works/create-intent}' IS NOT NULL;
ROLLBACK;
```

## Actions (actions)

The 2026-12-22 staging replica census found 2,283 JSON results in four service groups:
1,514 Threads, 305 Sessions, 277 History and 187 Environments. Only 1,518 were on
methods with binary replies too. Check all four groups; counts alone cannot prove replay
fidelity. Size batches by bytes as well as rows: History's 181 `read_session_events`
results alone accounted for about 56 MB.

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
- Policy: check serving and rollback revisions before upgrades. Goose 33 requires readers and
  writers independent of `binding_projection_supplied`. [Goose 40](../policy/internal/identitystore/migrations/00040_stop_policy_json.sql)
  requires binary readers. [Goose 41](../policy/internal/identitystore/migrations/00041_drop_policy_json.sql)
  requires all replicas to work without `policy_object.object`.
- GitHub Observer: trace `github_legacy_projection` in triggers and branch and fanout
  queries. Current webhook inputs can still require the function.
