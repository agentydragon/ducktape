# LLM raw-event archive

Archives raw LLM events from an S3 bucket into a [Borg](https://borgbackup.readthedocs.io/en/1.4-maintenance/) repository, one archive per UTC day folder, then deletes archived days older than a live window from the bucket.

First user: Langfuse's raw ingestion uploads (`langfuse` bucket, `events/otel/<project>/YYYY/MM/DD/HH/MM/*.json`, folders named for the UTC receipt time). Agent loops re-send the whole conversation on every call, so these files repeat each other heavily. Borg's content-defined chunking at ~4 KiB (`borg.py` `CHUNKER_PARAMS`) stores them about 50× smaller than the raw JSON, while keeping each file individually restorable. Context: #15022.

## Contract

- **Archive:** `<label>-YYYY-MM-DD` holds every object of that day folder at its S3 key, plus `llm-archive-manifest.jsonl` (key, size, ETag, `LastModified` as listed when archived). A day is archived once its UTC day has ended plus 1 h. The archive is checked against the listing before the run continues.
- **Delete:** only with `LLM_ARCHIVE_DELETE_SOURCE=true`, only days older than `LLM_ARCHIVE_LIVE_WINDOW_DAYS`. The day is listed again first; any object missing from the manifest or differing in size or ETag aborts the run with nothing deleted.
- **Never:** prune, delete or compact archives. The repository only grows.
- Days run oldest first; the first failure fails the run, so a stalled archiver shows up as a failed Job.

## Run

```bash
borg init --encryption repokey-blake2 /path/to/repository   # once; then `borg key export` and keep the key off-cluster
LLM_ARCHIVE_S3_ENDPOINT_URL=… LLM_ARCHIVE_BUCKET=langfuse \
LLM_ARCHIVE_PREFIX=events/otel/langfuse-litellm-project/ LLM_ARCHIVE_LABEL=langfuse-otel \
LLM_ARCHIVE_REPOSITORY=/path/to/repository LLM_ARCHIVE_LIVE_WINDOW_DAYS=90 LLM_ARCHIVE_DELETE_SOURCE=false \
AWS_ACCESS_KEY_ID=… AWS_SECRET_ACCESS_KEY=… BORG_PASSPHRASE=… \
  bazel run //llm_archive:cli_bin
```

**Gotcha:** the pinned Borg (`//third_party/borg`) is a PyInstaller one-file build that unpacks itself into `$TMPDIR` on every invocation; give it a writable `/tmp`. Keep `BORG_BASE_DIR` (cache, security state) on persistent storage, or every run rebuilds Borg's chunk cache.

## Restore

```bash
borg list /path/to/repository                                       # one archive per day
borg extract /path/to/repository::langfuse-otel-2026-12-14          # recreates the S3 key paths
borg extract --stdout /path/to/repository::langfuse-otel-2026-12-14 llm-archive-manifest.jsonl
```
