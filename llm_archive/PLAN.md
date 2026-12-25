# Langfuse archive rollout

## Finish the backlog

1. Check [Job progress](README.md#deployment) against the [December 25 checkpoint](docs/design.md#december-25). Keep the schedule suspended during catch-up. Check Jobs and Pods directly before any retry. A suspended CronJob can have a manual run in progress.
2. Watch `archived`, `deleted`, read retries, [SeaweedFS heartbeat loss](docs/design.md#december-17) and HDD contention. If a run fails, check [Borg locks](README.md#recovery) and wait for 10 minutes without `unregister disconnected volume server` or `vacuum … on` on the leader before retrying. Review vacuum mitigation if disruption recurs.
3. Before retiring [the legacy identity and credentials](../cluster/cdk8s/langfuse.py), verify a run in `llm-archive` both read **and deleted** through [the new identity](../cluster/cdk8s/langfuse_archive.py). An archive receipt alone cannot establish deletion.
4. After catch-up, record coverage by UTC day, pending deletions, whole-repository `borg info` and PVC usage with the [measurements](docs/design.md#measurements). Recalculate daily growth and headroom using deduplicated and compressed sizes. Verify a [restore](README.md#restore) and compare deletion volume with [physical space reclaimed](../cluster/docs/piraeus.md#seaweedfs-hdd-space-reclamation).
5. With manual runs stopped, enable nightly scheduling in [the CronJob](../cluster/cdk8s/langfuse_archive.py). Check the first scheduled pass archives the previous day and deletes only verified days outside the live window.

## Later decisions

- Review shortening the live window, [ClickHouse retention](https://github.com/agentydragon/ducktape/issues/15330) and an offsite copy on Atlas. Check retry, replay and trace needs before changing retention.
- [S3 repositories](docs/design.md#alternatives-with-s3-repositories) — explain why rustic ignored 4 KiB chunks. Rerun [the comparison](demo_rustic_vs_borg.sh) once effective sizes match. Then assess a public streaming entry point for `ReadSource`. Recheck packed S3 objects at Borg 2 release.
