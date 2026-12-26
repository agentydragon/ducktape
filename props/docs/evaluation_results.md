# Transfer Props evaluation results

Use this for completed runs between databases on the same Props schema with the same
specimens and model metadata. For a full database backup, use [`props db backup`](../cli/cmd_db.py).
Run results include prompts, responses and specimen content. Keep the archive private.

## Historical archives

The [OpenAI](openai_evaluation/results.sql.zst) and [local LLM](local_llm_evaluation/results.sql.zst)
archives were recorded in February 2026. Both import `container_stdout` and `container_stderr`,
which [#1899](https://github.com/agentydragon/ducktape/pull/1899) removed from `agent_runs`.
They also reset the specimen sequence `occurrence_ranges_id_seq`. Keep them for analysis.
Inspect the table headers without executing the SQL. For replay, start from the
[OpenAI checkout](https://github.com/agentydragon/ducktape/tree/7f352c6a0d3229e5bfeefeac7a674f45b00ddca1/props) or
[local LLM checkout](https://github.com/agentydragon/ducktape/tree/dc6525c6118badf5ff8403054906a0a7cd42cb8d/props)
that added the archive, with an isolated database matching its schema.

```bash
zstd -dc props/docs/openai_evaluation/results.sql.zst | grep '^COPY '
```

## Export

Let grading finish and pause writers. Set `SOURCE_DB` to the source database name and check
the PostgreSQL client connection settings. Choose a new private working directory outside
the checkout. The dump includes only the result tables and their owned sequences.
The destination keeps its own specimen data, model configuration, migration state and
agent credential salt.

```bash
set -eu
umask 077
: "${SOURCE_DB:?set the source database name}"
pg_dump --data-only \
  --table=public.agent_definitions \
  --table=public.agent_runs \
  --table=public.reported_issues \
  --table=public.reported_issue_occurrences \
  --table=public.grading_edges \
  --table=public.issue_clusters \
  --table=public.issue_cluster_members \
  --table=public.llm_requests \
  --file=results.sql "$SOURCE_DB"
zstd --ultra -22 results.sql
```

Compressing the whole SQL file lets zstd reuse repeated conversation prefixes across
`llm_requests` rows. The original OpenAI evaluation compressed to 197 KB, compared with
6 MB using per-row gzip.

## Import

1. Use a fresh, isolated destination with empty result tables. Import one trusted archive
   per database. Run and issue IDs can collide across exports.
2. Apply the same migrations and sync the source models and specimens before importing.
   The [backend startup sequence](../backend/app.py) applies migrations with `auto_migrate`,
   syncs model metadata from configuration and loads specimen bundles with `auto_sync_specimens`.
   To sync individual specimens, see [database setup](../db/README.md#schema-and-specimen-setup).
3. Stop writers, check the destination connection and set `TARGET_DB` to its database name.
   In a new private directory containing only the transferred `results.sql.zst`, run the
   commands below. Decompress first so a truncated archive fails before SQL execution.

```bash
set -eu
umask 077
: "${TARGET_DB:?set the empty destination database name}"
zstd -d results.sql.zst
psql -X --set=ON_ERROR_STOP=on --single-transaction --file=results.sql -d "$TARGET_DB"
```

A definition can reference the run that created it, and a run references its image definition.
One transaction lets PostgreSQL check [both deferred foreign keys](../db/migrations/versions/20261017000000_final_schema.py)
after all the rows have loaded. On failure, investigate the first error and retry in a fresh
destination. Sequence updates can survive rollback. Compare run counts and grading results
against the source before resuming work.
