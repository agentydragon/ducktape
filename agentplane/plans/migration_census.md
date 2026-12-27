# Checking stored data before a cutover

Run each block in its named database on a current replica. Check replay lag and record
the time and active staging images with the results. Treat a timeout or a
missing result as unknown. Recheck after a rollback or a change of writer. See
[cutover tasks](task_dag.md#stored-data-cutovers).

At 05:15 UTC on 2026-12-26 the staging primary (`postgres-1`) ran Environments Goose 33
and Dispatcher Goose 61. Sessions and Actions each had two ready replicas on `ab127cb`.
Actions started with `orchestration_v1` and no `hidden_actions` entry after
[the validator cleanup](https://github.com/agentydragon/ducktape/pull/28138).
See [Action result storage](#actions-actions) for the upgrade sequence.

At 06:50 UTC on 2026-12-26, all four EnvironmentTemplates were Ready and Synced at
their current generations. Their saved UIDs and image references matched the declarations.
All four settings files used `/runtime`, and all runner disks were on `cd154d2` with
the filename alias and sidecar reader removed. Both saved Pod specs passed `launch.pb`
and mounted the separate Runtime volume.

Both saved guests used [published revision `dda9b41`](https://github.com/agentydragon/ducktape/actions/runs/51901253946).
Its [service unit](../env/images/systemd/agentplane-environment-runtime.service) passes
`launch.pb` and requires a writable `/runtime`. The KubeVirt guest uses the `runtime`
virtiofs tag. The Firecracker guest uses ext4 on `/dev/vdh`, matching launcher `ac47fcd`.
Staging had no Environment records or live workloads to observe.

The [managed restart case](https://github.com/agentydragon/ducktape/pull/28198)
[passed on disposable K3s](https://app.buildbuddy.io/invocation/7bf273bb-4515-4dfa-b2df-fd01277c081d).
A suspend and resume replaced the Pod while preserving both PVC UIDs. Both incarnations
exposed the same HarnessStore UID in the mounted `launch.pb`, no UID sidecar and a writable
Runtime database on the separate `/runtime` mount. Guest coverage here is limited to the
published revisions and saved template checks above.

## Retired Environment bootstrap

Before [Goose 37](../controlplane/environments/README.md#upgrading-environments-with-legacy-launch-scripts),
check the `session_dispatcher` database at version 36. The three inventory counts should
match and all three legacy counts should be zero. A byte match is a candidate for
inspection with the record decoder. Never rewrite a protobuf by substring.

```sql
BEGIN READ ONLY;
SET LOCAL statement_timeout = '8s';
SET LOCAL search_path = environment_records, pg_catalog;
SELECT (SELECT max(version_id) FROM environments_goose_version WHERE is_applied) AS version,
       (SELECT count(*) FROM sandbox_record) AS records,
       (SELECT count(*) FROM environment_spec) AS specs,
       (SELECT count(*) FROM environment_record_details) AS details,
       (SELECT count(*) FROM environment_spec WHERE octet_length(bootstrap_utf8) > 0) AS nonempty_scripts,
       (SELECT count(*) FROM environment_idle_blocker WHERE reason = 'Bootstrap') AS blockers,
       (SELECT count(*) FROM environment_record_details
        WHERE position(convert_to('Bootstrapped', 'UTF8') in details_proto) > 0) AS condition_candidates;
ROLLBACK;
```

Check live writer and runner versions at cutover, including VM and restart paths.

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

## Retained executor addresses and Session placements

Before retiring the [namespace and owner readers](../controlplane/environments/SPEC.md#rolling-upgrade-of-environment-addresses)
or the [nested placement reader](../proto/sessionplacement/target.go), run the
[census](../sampler/cmd/retained_census/main.go) once per database. Build locally
without credentials. Run the binary in an authorized environment with `DATABASE_URL`
set privately to the corresponding read-only database URL for each invocation.
Do not send database credentials or retained payloads to a build runner.

```sh
bazelisk build //agentplane/sampler/cmd/retained_census
census=bazel-bin/agentplane/sampler/cmd/retained_census/retained_census_/retained_census
# Select the matching DATABASE_URL before each command.
"$census" session_dispatcher
"$census" central_sampler
"$census" sandbox_service
```

Each run streams one read-only PostgreSQL snapshot with a one-minute deadline.
It decodes stored protobufs before API normalization and prints only aggregate
counts. A successful exit means the scan completed. Compare `rows` with the
expected inventory below. Missing buckets count as zero only for a complete scan.

| Database             | What contributes to `rows`                                                                                          | What to check                                                                                                                                                                     |
| -------------------- | ------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `session_dispatcher` | Every `session.spec` plus every non-null `creation_spec`, including closed, archived and detached Sessions          | Current placement must match `sandbox_uid`. After handoff the original receipt can pin a different Environment. A null receipt uses the current spec for retries.                 |
| `central_sampler`    | Every `sampler_session.configuration`, including stopped conversations and missing conversation rows                | `namespace_owner` requires the matching legacy pair. `named_executor` and `uid_executor` omit both. The placement must be central and match the executor UID.                     |
| `sandbox_service`    | Every `session_history.feed_state` and every `thread_history_summary.attached`, including nulls and sealed journals | Check both copies. The summary can lag. `feed/all/uid_gap` also counts rows with a null, empty or noncanonical Environment UID, even without a snapshot. Do not add it to `rows`. |

Keep the corresponding reader while any `namespace_owner` or `nested` bucket remains,
including on closed or stopped records. Investigate decode errors, invalid or mixed
targets, mismatches, missing conversations and UID gaps before drawing conclusions.
Distinguish absent History snapshots and pre-placement attachments (`no_placement`)
from UID-only records. A missing Environment name alone is valid after transfer or
on a new central Session. Never recover a UID from a reused name.

In `sandbox_service`, separate missing Environment pins from missing execution
Identity pins across **all** retained journals. A writer account UID is neither pin.

```sql
BEGIN READ ONLY;
SET LOCAL statement_timeout = '10s';
SELECT count(*) AS journals,
       count(*) FILTER (WHERE nullif(environment_uid, '') IS NULL) AS missing_environment_uid,
       count(*) FILTER (WHERE nullif(execution_identity_uid, '') IS NULL) AS missing_identity_uid,
       count(*) FILTER (WHERE nullif(environment_uid, '') IS NULL
                          AND nullif(environment_name, '') IS NOT NULL) AS name_only
FROM public.session_history;
ROLLBACK;
```

These counts cannot establish replay safety. They do not compare complete creation
requests, unknown fields, setup bytes, authenticated owners, incarnation or generation
fences, journal cursors or seals. On isolated fixtures retry the original create after
handoff, reject a changed UID, and verify a stopped sampler can reopen with its original
executor and History protection binding. Check retained Action arguments and results,
Runtime storage, launch files, checkpoints and restartable images separately. Do not
rewrite receipts, executor bytes or journal pins to clear a count. Before selecting Sessions,
follow the [executor migration checks](../sampler/README.md#running). The sampler census
does not inspect `sampler_journal_protection.binding` or verify external routing labels.

### Deleted executor checks

Compare read-only snapshots by UID. Keep payloads inside the
authorized environment and report aggregate counts. Repeat after draining named writers
and open streams: a sampler lease alone does not establish whether a stream is open.

1. For each retained executor missing from `environment_records.sandbox_record`, look up
   its exact UID in Dispatcher's `public.deleted_sandbox.sandbox_uid`. Count a missing
   tombstone or a UID present in both tables as unresolved. A tombstone confirms deletion
   but stores no name, namespace or credential. Verify those against an authoritative
   pre-deletion record and credential registration for that UID. Never substitute a
   current Environment with the same name.
2. Match the sampler Session and source to History's `session_history.id` and `source_id`.
   Compare execution Identity name and UID, executor UID and any retained Environment
   name. Check any local protection binding against the original configuration and
   writer. No local binding does not imply that History has no journal.
3. Count journals with a legacy ServiceAccount writer separately. Even with matching
   executor and execution Identity, History requires the sampler service URI for
   [prefix protection](../history_service/internal/storage/protection.go). Removing
   the executor name cannot grant that authority. Preserve the writer and cursor.

Leave Sessions with missing evidence, conflicting pins or unresolved writer exceptions
out of `sampler_executor_selection`. Check Policy's `workload_registration` by
`environment_uid`, compare the namespace and names, and confirm that
`workload_registration_issued_uri` records the expected URI for that registration UID.
A revoked registration can corroborate a deleted target's history but cannot
authorize a live connection. Recheck deleted targets separately from live ones.

## Actions (actions)

[Action results](task_dag.md#action-result-storage) retain the JSON returned at completion.
On 2026-12-27 at 23:13 UTC the staging primary had applied Goose 35 and 36. Both Actions
replicas ran `4b6228e`. The backfill record and the `result_field` and `result_proto`
columns were gone; 57,517 executions had a JSON result.

To upgrade a populated database through the binary result retirement:

1. Deploy the [JSON writer](https://github.com/agentydragon/ducktape/pull/28520) everywhere.
2. Run the [Goose 31 backfill](https://github.com/agentydragon/ducktape/pull/28522)
   until System shows `action_result_json` finished. Before the next
   release, check for late writes with `SELECT count(*) FROM action_execution WHERE result_proto IS NOT NULL`.
   If any remain, stop and schedule a repair pass.
3. Deploy the [Goose 34 reader](https://github.com/agentydragon/ducktape/pull/28531).
   This release requires completion, rejects new binary results,
   validates existing rows and stops reading the binary columns.
4. Wait until every replica and rollback candidate uses the JSON-only reader. Then deploy
   [Goose 35 and 36](https://github.com/agentydragon/ducktape/pull/28543) to retire the
   job and remove both obsolete columns. Keep the Goose 34 reader as the oldest rollback target.

## Other retained data

- App: migration 15 is deployed; the current census has no null draft bodies and migration 14's
  `thread_draft_legacy_replay` table is absent. Visible drafts can retain their original IDs until
  edited or discarded.
- Policy: Goose 41 is deployed; the policy JSON object and `binding_projection_supplied` have been
  removed. The old Goose 32/33 mixed-version rollout is complete.
- GitHub Observer: trace `github_legacy_projection` in triggers and branch and fanout
  queries. Current webhook inputs can still require the function.
