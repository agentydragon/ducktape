# Checking stored data before a cutover

Run each block in its named database on a current replica. Check replay lag and record
the time and active staging images with the results. Treat a timeout or a
missing result as unknown. Recheck after a rollback or a change of writer. See
[cutover tasks](task_dag.md#stored-data-cutovers).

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

## Retained executor addresses and Session placements

Live executor calls and new History announcements accept UID-only addresses. Before retiring the
Session store's [namespace and owner reader](../proto/sessionplacement/target.go) (`ValidExecutorLegacy`)
or rolling out direct-only placement validation, run the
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

| Database             | What contributes to `rows`                                                                                           | What to check                                                                                                                                                                     |
| -------------------- | -------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `session_dispatcher` | Every `session.spec` plus every non-null `creation_spec`, including closed, archived and detached Sessions           | Current placement must match `sandbox_uid`. After handoff the original receipt can pin a different Environment. A null receipt uses the current spec for retries.                 |
| `central_sampler`    | Every `sampler_session.configuration`, including stopped conversations and missing conversation rows                 | `namespace_owner` requires the matching legacy pair. `named_executor` and `uid_executor` omit both. The placement must be central and match the executor UID.                     |
| `sandbox_service`    | Every `session_history.feed_state` and every `session_history_summary.attached`, including nulls and sealed journals | Check both copies. The summary can lag. `feed/all/uid_gap` also counts rows with a null, empty or noncanonical Environment UID, even without a snapshot. Do not add it to `rows`. |

For PostgreSQL records, only the census decodes nested placement targets. Block the corresponding rollout
while any `namespace_owner` or `nested` bucket remains,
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

### Restartable Runtime volumes

Older Runtimes stored the hosted placement in a COSI SessionRecord in `session-resources.db`.
The [restore path](../env/runtime/internal/retained/resources.go) upgrades a complete nested
Environment name and canonical UID to that same direct UID. It never looks up a name. Mixed,
duplicate or incomplete targets and unrecognized nested fields block restore. Other placement fields,
Identity and HarnessStore pins, receipts and seals survive. The load validates every record before
writing changes. A restart can safely resume a partially written upgrade.

Launch files carry Environment and scope pins. SQLite journal entries carry events and placement generation.
Neither contains the Session placement to migrate. Before rollout, verify a seeded old database reopens
twice and that an invalid record prevents upgrades from being written. For rollback use the preceding
reader that accepts direct UIDs. Do not reconstruct names or rewrite the journal.

### Action receipts

In `actions`, count both requests and executions. One result can contain placements for many Sessions.
This check finds literal ProtoJSON placement keys, including the snake-case spellings of the variants.
It does not decode opaque strings or prove the identity behind a UID. Limit JSONB conversion to candidate
documents because unrelated JSON strings can contain escaped NULs. Treat conversion errors as unresolved.

```sql
BEGIN READ ONLY;
SET LOCAL statement_timeout = '10s';
WITH documents AS (
    SELECT 'arguments' AS source, id, state, arguments::jsonb AS doc FROM public.action_request
    WHERE arguments::text LIKE '%"placement"%'
    UNION ALL
    SELECT 'result', id, state, result::jsonb FROM public.action_execution WHERE result::text LIKE '%"placement"%'
), placements AS (
    SELECT source, id, state, f.value AS p
    FROM documents
    CROSS JOIN LATERAL jsonb_path_query(doc, 'strict $.** ? (@.type() == "object" && exists (@."placement"))') o
    CROSS JOIN LATERAL jsonb_each(CASE WHEN jsonb_typeof(o->'placement') = 'object'
                                     THEN o->'placement' ELSE '{}'::jsonb END) f
    WHERE f.key IN ('environmentHosted', 'environment_hosted', 'centralSamplerV1', 'central_sampler_v1')
), shapes AS (
    SELECT source, id, state,
           p ?| ARRAY['environment', 'executorEnvironment', 'executor_environment'] AS nested,
           p ?| ARRAY['environmentUid', 'environment_uid', 'executorEnvironmentUid', 'executor_environment_uid'] AS direct
    FROM placements
)
SELECT source, state, count(DISTINCT id) AS documents, count(*) AS placements,
       count(DISTINCT id) FILTER (WHERE nested) AS legacy_documents,
       count(*) FILTER (WHERE nested) AS legacy_placements,
       count(*) FILTER (WHERE direct) AS direct_placements,
       count(*) FILTER (WHERE direct AND nested) AS mixed,
       count(*) FILTER (WHERE NOT (direct OR nested)) AS missing
FROM shapes GROUP BY source, state ORDER BY source, state;
ROLLBACK;
```

Investigate nonterminal work before removing a reader. A successful execution cannot be
[claimed again](../action_service/internal/store/executions.go). Its
[stored result](../action_service/internal/store/requests.go) remains JSON. Preserve the original
arguments and results for idempotency and audit. Check consumers of historical JSON separately from
readers of binary Session records.

### Deleted executor checks

Compare read-only snapshots by UID. Keep payloads inside the
authorized environment and report aggregate counts. Repeat after draining named writers
and open streams: a sampler lease alone does not establish whether a stream is open.

1. For each retained executor missing from `environment_records.sandbox_record`, look up
   its exact UID in Dispatcher's `public.deleted_environment.environment_uid`. Count a missing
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

## Other retained data

- GitHub Observer: trace `github_legacy_projection` in triggers and branch and fanout
  queries. Current webhook inputs can still require the function.
