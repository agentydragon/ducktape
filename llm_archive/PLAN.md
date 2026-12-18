# Plan: Langfuse OTel backlog run, then the schedule

Measurements and the incident behind this plan: [docs/design.md](docs/design.md) § Measurements, § Operation.

## Status (2026-12-17 17:20 UTC)

- Deletion on (#25894); CronJob `langfuse/langfuse-archive` still **suspended**.
- Retired `events/<project>/trace/` prefix: archived as `langfuse-trace-legacy` and deleted from the bucket (#25491, Job removed in #25836).
- Hand run, Job `langfuse/langfuse-archive-first-delete` (15:11 UTC): archived and deleted every day 2026-06-05…08-05. Failed while archiving 08-06 during a SeaweedFS vacuum / heartbeat storm; nothing of 08-06 was deleted. **Job suspended** at 17:15:46 so its retry would not add load.
- Left in `events/otel/langfuse-litellm-project/2026/` (`fs.du`, 2026-12-17 ~16:40): Jul 2.2 GB (now deleted), Aug 210 GB, Sep 62 GB, Oct 156 GB, Nov 425 GB, Dec 842 GB. Deletion applies up to ~09-17 (90-day window); the rest is archived only.

## Next

1. **Wait for SeaweedFS to settle:** no `unregister disconnected volume server` and no `vacuum … on` lines in the leader master's log for 10 min (`kubectl -n seaweedfs logs seaweedfs-master-2 --since=10m`).
2. **Decide how to keep vacuum from destabilizing SeaweedFS** before resuming (options in design.md § Operation). Resuming unchanged will likely trigger more vacuums as August days (~7 GB/day) are deleted.
3. **Check the repository lock**, then resume:
   - `kubectl -n langfuse delete job langfuse-archive-first-delete`.
   - One-off Job from the CronJob's `jobTemplate` (current image tag), command `sh -c 'B=$(find / -name borg_bin -path "*third_party/borg*" | head -1); $B list /var/lib/llm-archive/repository'`. A `lock` error with no archiver pod running → same Job with `$B break-lock …`.
   - `kubectl -n langfuse create job --from=cronjob/langfuse-archive langfuse-archive-manual-$(date +%s)`; it resumes at 08-06 (finished days are skipped, pending deletions finish).
4. **Watch the run:** `kubectl -n langfuse logs job/<name> | grep -E 'archived|deleted'`; master unregister count as above. Expect at most 4 MB/s (the read cap) plus ~2.5 min per day; ~1.7 TB → ~5¼ days (within the 7-day `activeDeadlineSeconds`; a timed-out run just resumes).
5. **After it completes:** `borg info` on the whole repository (one-off Job as in 3) → record the dedup/compression split in design.md § Measurements.
6. **Unsuspend the CronJob:** `suspend=False` in [`langfuse_archive.py`](../cluster/cdk8s/langfuse_archive.py) (nightly 02:00 UTC; each run archives yesterday and deletes the day leaving the window).
7. **Later:** tighten `live_window_days` (bucket grows until the 90-day window fills, ~50 GB/day raw); ClickHouse TTL (#15330); offsite copy to atlas. The 400 Gi PVC holds the projected ~85 GB plus ~2–3 GB/day for years.
