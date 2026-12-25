# LLM raw-event archive

Archives raw LLM events from an S3 bucket into a [Borg](https://borgbackup.readthedocs.io/en/1.4-maintenance/) repository, one archive per UTC day folder, then deletes archived days older than a live window from the bucket.

First user: Langfuse's raw ingestion uploads (`langfuse` bucket, `events/otel/<project>/YYYY/MM/DD/HH/MM/*.json`, folders named for the UTC receipt time). Agent loops re-send the whole conversation on every call, so these files repeat each other heavily. Borg's content-defined chunking at ~4 KiB (`borg.py` `CHUNKER_PARAMS`) stores a December sample 48.5× smaller than the raw JSON, while keeping each file individually restorable. Decisions, measurements and the restore drill: [docs/design.md](docs/design.md).

## Contract

- **Archive:** `<label>-YYYY-MM-DD` holds every object of that day folder at its S3 key, plus `llm-archive-manifest.jsonl` (key, size, ETag, `LastModified` as listed when archived). A day is archived once its UTC day has ended plus 1 h. The archive is checked against the listing before the run continues.
- **Delete:** only with `LLM_ARCHIVE_DELETE_SOURCE=true`, only days older than `LLM_ARCHIVE_LIVE_WINDOW_DAYS`. The day is listed again first; any object missing from the manifest or differing in size or ETag aborts the run with nothing deleted.
- **Never:** prune, delete or compact archives. The repository only grows.
- **Read rate:** object bytes are capped at `LLM_ARCHIVE_MAX_READ_BYTES_PER_SECOND` (`s3transfer`'s bandwidth limit) and, if set, GETs started at `LLM_ARCHIVE_MAX_GETS_PER_SECOND`.
- Days run oldest first; the first failure fails the run, so a stalled archiver shows up as a failed Job.
- **`prefix` command (retired sources):** everything under `LLM_ARCHIVE_PREFIX` goes into one archive named `LLM_ARCHIVE_ARCHIVE`, with the same manifest and check; then, with `LLM_ARCHIVE_DELETE_SOURCE=true`, it is deleted under the same rule. A rerun skips an archive that already exists. For prefixes that no longer receive writes.

## Deployment

[`langfuse_archive.py`](../cluster/cdk8s/langfuse_archive.py): CronJob `langfuse-archive` in namespace `llm-archive`, **suspended**, deletion on, 90-day window. Repository and `BORG_BASE_DIR` on PVC `langfuse-archive` (`piraeus-hdd-2`). The repository is unencrypted and created by the first run, so there is no key or passphrase to keep.

```bash
kubectl -n llm-archive create job --from=cronjob/langfuse-archive langfuse-archive-manual-$(date +%s)
kubectl -n llm-archive logs -f job/langfuse-archive-manual-…
```

**Gotcha:** `concurrencyPolicy: Forbid` does not cover Jobs created by hand; start one only when none is running (Borg's repository lock would fail the second anyway).

**Gotcha:** the PVC binds only when the first Job's pod is scheduled (`WaitForFirstConsumer`). Until then the `langfuse` Flux Kustomization reports not Ready.

## Run locally

```bash
LLM_ARCHIVE_S3_ENDPOINT_URL=… LLM_ARCHIVE_BUCKET=langfuse \
LLM_ARCHIVE_PREFIX=events/otel/langfuse-litellm-project/ LLM_ARCHIVE_LABEL=langfuse-otel \
LLM_ARCHIVE_REPOSITORY=/path/to/repository LLM_ARCHIVE_LIVE_WINDOW_DAYS=90 LLM_ARCHIVE_DELETE_SOURCE=false LLM_ARCHIVE_MAX_READ_BYTES_PER_SECOND=4000000 \
AWS_ACCESS_KEY_ID=… AWS_SECRET_ACCESS_KEY=… \
  bazel run //llm_archive:cli_bin -- days
```

The repository is created if its path does not exist; its parent must.

**Gotcha:** the pinned Borg (`//third_party/borg`) is a PyInstaller one-file build that unpacks itself into `$TMPDIR` on every invocation; give it a writable `/tmp`. Keep `BORG_BASE_DIR` (cache, security state) on persistent storage: otherwise every run rebuilds Borg's chunk cache, and Borg refuses the unencrypted repository as unknown.

## Restore

```bash
borg list /path/to/repository                                       # one archive per day
borg extract /path/to/repository::langfuse-otel-2026-12-14          # recreates the S3 key paths
borg extract --stdout /path/to/repository::langfuse-otel-2026-12-14 llm-archive-manifest.jsonl
```
