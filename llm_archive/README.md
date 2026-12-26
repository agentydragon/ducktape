# Langfuse raw-event archive

[Rollout plan](PLAN.md) · [Format and measurements](docs/design.md) · [Restore drill](docs/design.md#restore-drill)

## Contract

[Archiver](archiver.py) · [Settings](settings.py) · [Borg 1.4](https://borgbackup.readthedocs.io/en/1.4-maintenance/)

- `days` walks `events/otel/<project>/YYYY/MM/DD/` by UTC receipt day, oldest first. Archive each day at least 1 h after its end as `<label>-YYYY-MM-DD`. Preserve S3 keys and add `llm-archive-manifest.jsonl` with key, size, ETag and last modification time.
- `prefix` takes a **retired**, write-free `LLM_ARCHIVE_PREFIX` into one `LLM_ARCHIVE_ARCHIVE`. No age check. With deletion enabled, the same manifest checks apply.
- `LLM_ARCHIVE_DELETE_SOURCE=true` permits bucket deletion. For `days`, require `day < UTC date at pass start − LLM_ARCHIVE_LIVE_WINDOW_DAYS`. Verify Borg paths and sizes against the manifest. Relist S3. Every remaining object must match an archived key, size and ETag. A new key or mismatch at this check aborts deletion of that group. Listing and deletion are separate calls. Keep writers off eligible prefixes.
- First failure stops the pass. [Batched deletes](object_store.py) can partially succeed. Reruns skip existing archives and recheck remaining objects before resuming deletion. Never prune, delete or compact Borg archives.

## Deployment

[CDK8s](../cluster/cdk8s/langfuse_archive.py) · `llm-archive/langfuse-archive` · CronJob suspended, 02:00 UTC, source deletion enabled, 30-day window. Seven-day deadline. Read the actual Job spec for its [limits](docs/design.md#operation). A template update affects future Jobs.

**One writer.** `Forbid` covers scheduled runs only. Check active Jobs **and** Pods, including terminating or orphaned Pods, before manual launch from the CronJob template. Follow container `archive`. Look for `archived <name>` and `deleted <name> from the bucket` separately.

**Only copy of deleted days.** PVC `langfuse-archive` (400 GiB, `piraeus-hdd-2`) binds the retained PV named by `_VOLUME`. Verify the binding and repository before any run. Never replace that PV. The unencrypted repository and `BORG_BASE_DIR` share the PVC.

## Recovery

- [SIGTERM](cli.py) lets [Borg](borg.py) release its lock. OOM or node loss can leave a stale lock. Do not share `BORG_HOST_ID` across Pods. Overlapping Pods could clear a live lock or mistake a reused PID for its owner.
- With all writers stopped, use the CronJob Pod template with the archive command **replaced** by a Borg inspection. Preserve mounts, UID and `BORG_BASE_DIR`. Locate `third_party/borg/borg_bin` in the image runfiles. Check `borg list /var/lib/llm-archive/repository`. Use `borg break-lock` only for a confirmed stale lock with no live Borg process. Recheck before retrying.

## Run locally

Supply the S3 endpoint, `AWS_ACCESS_KEY_ID` and `AWS_SECRET_ACCESS_KEY` through the environment. Use a private scratch path outside the production repository. The parent must exist. [Initialization](borg.py) creates an unencrypted repository when the path is absent.

```bash
LLM_ARCHIVE_S3_ENDPOINT_URL="${S3_ENDPOINT:?}" LLM_ARCHIVE_BUCKET=langfuse \
LLM_ARCHIVE_PREFIX=events/otel/langfuse-litellm-project/ LLM_ARCHIVE_LABEL=langfuse-otel \
LLM_ARCHIVE_REPOSITORY="${workdir:?}/repository" LLM_ARCHIVE_LIVE_WINDOW_DAYS=90 \
LLM_ARCHIVE_DELETE_SOURCE=false LLM_ARCHIVE_MAX_READ_BYTES_PER_SECOND=4000000 \
  bb run //llm_archive:cli_bin -- days
```

The [pinned Borg](../third_party/borg/) unpacks into writable `$TMPDIR` on each invocation. Keep `BORG_BASE_DIR` across runs for the chunk cache and repository trust state.

## Restore

Use an empty private directory. Extraction recreates S3 key paths. Inspect the manifest to select individual keys.

```bash
borg list "$repository"
borg extract --stdout "$repository::$archive" llm-archive-manifest.jsonl
borg extract "$repository::$archive" "$key"
```

The [original drill](docs/design.md#restore-drill) rereads every source object. Use it only with intact sources. For deleted days check the restored files against their manifest.
