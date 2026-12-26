# Checking stored data before a cutover

Run each block in its named database on a current replica. Check replay lag and record
the time and active staging images with the results. Treat a timeout or a
missing result as unknown. Recheck after a rollback or a change of writer. See
[cutover tasks](task_dag.md#stored-data-cutovers).

At 05:15 UTC on 2026-12-26 the staging primary (`postgres-1`) ran Environments Goose 33
and Dispatcher Goose 61. Sessions and Actions each had two ready replicas on `ab127cb`.
Actions started with `orchestration_v1` and no `hidden_actions` entry after
[the validator cleanup](https://github.com/agentydragon/ducktape/pull/28138).
The [Action result storage decision](#actions-actions) remains paused.

All four EnvironmentTemplates were Ready and Synced at their current generations. Saved
UIDs and image references matched the declarations. Both Pod specs passed `launch.pb`
and mounted `/runtime`. The four runner disks and Firecracker launcher were on `ac47fcd`,
but both guest images were still on `251c063`. Those units pass `launch.json` and lack
the writable Runtime mount. No Environment was active. Check the
[launch rollout](task_dag.md#runtime-launch-compatibility) before relying on guest startup.

## Environments and Dispatcher (session_dispatcher)

Check schema versions first. Expect [typed records](../controlplane/environments/README.md#typed-environment-fields)
for every Environment, including binary details.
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

[Goose 61](https://github.com/agentydragon/ducktape/pull/28126) removed the empty
`dispatch_tombstone` table and both legacy triggers and functions. Comparing the 04:54
and 05:15 UTC primary snapshots, all 69,949 commands matched their Sessions. The checksum
over positions, command IDs, Session IDs, Sandbox names and UIDs, and command bytes was
unchanged. The dispatch-watch cursor floor stayed at 96,822. The separate Environment
deletion fence remains in use. The [integration tests](https://app.buildbuddy.io/invocation/2b059454-7617-4bb1-b97c-7e4565c09ffd)
checked migration safety and stale cursor rejection on active and resumed watches.

```sql
BEGIN READ ONLY;
SET LOCAL statement_timeout = '10s';
SELECT count(*) AS dispatch_rows,
       count(*) FILTER (WHERE s.session_id IS NOT NULL) AS matching_sessions,
       count(*) FILTER (WHERE s.session_id IS NULL) AS missing_sessions,
       to_regclass('public.dispatch_tombstone') IS NULL AS tombstones_retired,
       (SELECT pruned_through FROM public.dispatch_watch_retention WHERE singleton) AS cursor_floor
FROM public.dispatch d
LEFT JOIN public.session s USING (session_id, sandbox_name, sandbox_uid);
ROLLBACK;
```

## Actions (actions)

**Paused by the operator on 2026-12-25 (Pacific time).** The [storage decision](task_dag.md#action-result-storage)
is open. Use these counts for inventory only.

On 2026-12-26 at 03:28 UTC, staging (Actions Goose 29) had 802 JSON results across
four service groups. History had 310, Sessions 305, Environments 187 and Threads zero.
The Threads [verifier](https://github.com/agentydragon/ducktape/pull/27304) and
[backfill](https://github.com/agentydragon/ducktape/pull/27331) already landed.
The query also lists opaque tool results, which are outside this decision.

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

If conversion resumes, verify replay against each historical RPC type and field selection,
including methods with no recent calls. Bound batches by bytes and rows because History
can return large event lists.

If Thread JSON reappears after a rollback or writer change, run `actions audit-thread-results` with
`AGENTPLANE_ACTIONS_DATABASE_URL` set to the database under review. It streams JSON results from a
read-only snapshot with a one-minute timeout, without starting the service or running migrations.
It checks the original JSON against the binary result reader's output without executing Actions.
Object order and whitespace may differ; values, field names and presence must match. Any
`Unverified` result (including an unknown method) causes a nonzero exit.

## Other retained data

- App: migration 15 is deployed; the current census has no null draft bodies and migration 14's
  `thread_draft_legacy_replay` table is absent. Visible drafts can retain their original IDs until
  edited or discarded.
- Policy: Goose 41 is deployed; the policy JSON object and `binding_projection_supplied` have been
  removed. The old Goose 32/33 mixed-version rollout is complete.
- GitHub Observer: trace `github_legacy_projection` in triggers and branch and fanout
  queries. Current webhook inputs can still require the function.
