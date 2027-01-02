# Checking stored data before a cutover

Run each block in its named database on a current replica. Check replay lag and record
the time and active staging images with the results. Treat a timeout or a
missing result as unknown. Recheck after a rollback or a change of writer. See
[cutover tasks](task_dag.md#stored-data-cutovers).

## Sampler and History backfill retirement

Check the **applied** Goose version in the App's System view before looking for job
completion times. Record the running image on each replica separately from the rendered
pin. A replica can report a newer database version than its binary knows.

| Database                    | Before retirement: required version and completed jobs                                                                                                                                                                                                            | Retirement                                        |
| --------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------- |
| Sampler (`central_sampler`) | At least 106: [104](../sampler/migrations/00104_drop_intent_json.sql) drops the JSON columns and [106](../sampler/migrations/migrations.go) checks the Identity rewrite. Record `recipe_protos`, `intent_protos`, `interrupt_protos` and `session_identity_uids`. | [108](../sampler/migrations/migrations.go)        |
| History (`sandbox_service`) | At least 64: [64](../history_service/migrations/00064_drop_payload_chunk_text.sql) drops the old text column. Record `payload_chunk_content`.                                                                                                                     | [65](../history_service/migrations/migrations.go) |

- **Before the retirement version**, capture each job's completion time. Missing or unfinished
  jobs block the upgrade on a populated database. Run the previous release until they finish.
  A fresh database with all source tables empty needs no completion records.
- **At or beyond the retirement version**, missing progress rows are expected:
  [`Set.Retire`](../postgres/background/background.go) checks the records and deletes them
  in the migration transaction. Use the applied version as evidence of retirement. Do not
  rerun a backfill to recreate its progress row.

See the [squash procedure](../postgres/background/README.md#squashes) for upgrade and rollback checks.

## Sampler Chat Completions compaction marker

Before stopping writes of `sampler_compaction_summary`, verify that all serving and
rollback Sampler images recognize restored handoffs by typed origin. After the last
marker writer is gone, check `central_sampler` before removing the read fallback.
Restart the census if a marker writer returns.

In psql, start one read-only snapshot and set the first cursor:

```sql
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SET LOCAL statement_timeout = '10s';
```

```psql
\set after_id ''
```

Run this page query. Set `after_id` to the returned `next_after_id` and repeat in the
same transaction until `context_rows` is zero. Add the two counts across the pages,
then end the transaction with `ROLLBACK`.

```sql
WITH page AS MATERIALIZED (
    SELECT id, api, content_id
    FROM public.sampler_context
    WHERE id > :'after_id'
    ORDER BY id
    LIMIT 1000
), refs AS MATERIALIZED (
    SELECT page.id, page.api, entry.kind, entry.payload,
           CASE WHEN page.api = 'chat_completions' AND entry.kind = 'sampler_context_record'
                THEN convert_from(entry.payload, 'UTF8')::jsonb
           END AS wrapper
    FROM page
    JOIN public.sampler_content AS entry ON entry.id = page.content_id
)
SELECT count(*) AS context_rows, max(refs.id) AS next_after_id,
       count(*) FILTER (
           WHERE refs.api = 'chat_completions'
             AND (refs.wrapper #>> '{origin,kind}') IS DISTINCT FROM 'compaction'
             AND position(
                 convert_to('"sampler_compaction_summary":true', 'UTF8')
                 IN CASE WHEN refs.kind = 'chat_completions_message' THEN refs.payload
                         WHEN native.kind = 'chat_completions_message' THEN native.payload
                    END
             ) > 0
       ) AS marker_candidates,
       count(*) FILTER (WHERE refs.wrapper IS NOT NULL
                        AND native.kind IS DISTINCT FROM 'chat_completions_message') AS unresolved_wrappers
FROM refs
LEFT JOIN public.sampler_content AS native ON native.id = refs.wrapper ->> 'native_id';
```

Both totals must be zero to clear the gate without further investigation. A direct
message has no typed origin; a wrapped message relies on the marker only if its
origin does not already identify it as compaction. The byte search is conservative:
it can also find nested fields in canonical JSON or records no longer reachable
from a retained context. Investigate nonzero counts before deciding whether the
read fallback is still needed. An unresolved wrapper or an interrupted snapshot
leaves the result unknown.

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

The current [Runtime reader](../env/runtime/internal/retained/resources.go) requires a direct
Environment UID in each COSI SessionRecord in `session-resources.db`. It does not upgrade nested
placements on restore ([#29064](https://github.com/agentydragon/ducktape/pull/29064)).
If a retained volume is discovered with nested placements, stop and review recovery before
attaching it. The [intermediate reader](https://github.com/agentydragon/ducktape/pull/28815)
could upgrade a complete nested target using its stored UID. Do not reconstruct names or rewrite
the journal. Launch files and SQLite journal entries do not store the Session placement.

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
