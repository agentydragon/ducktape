# Checking stored data before a cutover

Run each block in its named database on a current replica. Check replay lag and record
the time and active staging images with the results. Treat a timeout or a
missing result as unknown. Recheck after a rollback or a change of writer. See
[cutover tasks](task_dag.md#stored-data-cutovers).

## Sampler and History backfill retirement

In the App's **System** view, record the schema version and the completion time of each
job. Check the rendered image pins and the running replicas separately: the view can
report the database version through a replica that still runs older code.

| Service                     | Contract to verify on every replica                                                                                                                                                                                                                       | Finished jobs to record                                                       |
| --------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------------- |
| Sampler (`central_sampler`) | [Goose 104](../sampler/migrations/00104_drop_intent_json.sql) drops the intent, interrupt, and recipe JSON columns; [106](../sampler/migrations/migrations.go) requires the Session Identity rewrite. Require at least 106 before retiring all four jobs. | `recipe_protos`, `intent_protos`, `interrupt_protos`, `session_identity_uids` |
| History (`sandbox_service`) | [Goose 64](../history_service/migrations/00064_drop_payload_chunk_text.sql) drops the old payload chunk text column.                                                                                                                                      | `payload_chunk_content`                                                       |

Capture the completion records before a retirement removes them. A missing or unfinished
job blocks retirement on a populated database. Use the [squash procedure](../postgres/background/README.md#squashes)
to check the upgrade and rollback images before changing the migration registrations.

## Environments and Dispatcher (session_dispatcher)

Check schema versions first. Expect [typed records](../controlplane/environments/README.md#typed-environment-fields)
for every Environment.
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
       count(c.environment_uid) AS binary_receipts
FROM environment_records.environment_record r
LEFT JOIN environment_records.environment_spec s ON s.environment_uid = r.uid
LEFT JOIN environment_records.environment_lifecycle l ON l.environment_uid = r.uid
LEFT JOIN environment_records.environment_create_receipt c ON c.environment_uid = r.uid;
ROLLBACK;
```

## Retained placements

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
