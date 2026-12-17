# SeaweedFS filer change log retention

The two filers share the current namespace in PostgreSQL. They append metadata
changes under `/topics/.system/log/YYYY-MM-DD/` for subscribers and replay.
These logs can include credentials. Inspect directory names, times and sizes only.

The `filer-log-purge` AdminScript runs daily at 04:47 UTC. SeaweedFS 4.58
[`fs.log.purge`](https://github.com/seaweedfs/seaweedfs/blob/4.58/weed/shell/command_fs_log.go)
deletes entire directories whose modification time is at least 30 days old.
It discovers registered filers and acts on this path across collections. The
cutoff uses the directory mtime, so a late entry in an old directory can be
lost. There is no dry run. `-v` logs deletions.

The scheduled command omits `-force`. The shell can move the cutoff back to
protect logs needed by TTLs, S3 lifecycle rules, replay jobs and filer sync.
If a retention check fails, the command skips that filer and reports the
failure. Check the job output for retained dates and verify any other
subscribers separately.

## Before enabling the schedule

1. Confirm both filers have rolled out the dedicated collection. Look for
   `system metadata logs will be stored in collection "filer-meta"` on both
   and check `volume.list` for new writes with replication `001`. Existing
   chunks stay in the unnamed collection until their log entries expire.
2. Query `filer_pb.SeaweedFiler/ListMetadataSubscribers` on each filer
   separately. The RPC lists connected clients only. Check deployed and
   offline sync, backup and lifecycle readers separately for saved offsets
   and required replay windows. Delay rollout if any reader needs older
   history or an investigation needs those logs. Arrange a fresh baseline
   for lagging readers before purging.
3. In `weed shell`, list `fs.ls /topics/.system/log`. Check directory mtimes
   with `fs.meta.cat /topics/.system/log/YYYY-MM-DD` and sizes with
   `fs.du /topics/.system/log/YYYY-MM-DD`. Check for unexpected children
   and recent writes in old directories before the first large purge.
   The first scheduled run includes the entire eligible backlog.

## Verify and recover

Check the CronJob and its most recent Job in namespace `seaweedfs`. Compare the
reported deletions with the surviving directories and confirm recent logs
continue growing. A successful Job alone cannot prove complete removal.
The overdue alert uses the CronJob's last success, falling back to creation
time until its first success.

To pause, set `suspend=True` on the purge AdminScript in GitOps and verify the
generated CronJob is suspended. An active Job can still finish. Suspension
cannot recover deleted history. Resolve connectivity or storage errors and
recheck the remaining dates before resuming.

Deleted chunks release disk space during volume vacuum. Check replica health,
free space for a temporary copy and deleted bytes with `volume.list` before
any manual vacuum. Never drop the unnamed collection. Other data can share it.
