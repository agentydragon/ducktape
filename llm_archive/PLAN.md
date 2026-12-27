# Langfuse archive rollout

## After the backlog

1. Retire [the legacy identity and credentials](../cluster/cdk8s/langfuse.py). `llm-archive/langfuse-archive-manual-20261226` read and deleted through [the new identity](../cluster/cdk8s/langfuse_archive.py) on 2026-12-26.
2. Record coverage by UTC day, pending deletions, whole-repository `borg info` and PVC usage with the [measurements](docs/design.md#measurements). Recalculate daily growth and headroom using deduplicated and compressed sizes. Verify a [restore](README.md#restore) and compare deletion volume with [physical space reclaimed](../cluster/docs/piraeus.md#seaweedfs-hdd-space-reclamation).
3. Check the first scheduled pass of [the CronJob](../cluster/cdk8s/langfuse_archive.py) archives the previous day and deletes only verified days outside the live window.

## Later decisions

- Review [ClickHouse retention](https://github.com/agentydragon/ducktape/issues/15330) and an offsite copy on Atlas. Check retry, replay and trace needs before changing retention.
- [S3 repositories](docs/design.md#alternatives-with-s3-repositories) — explain why rustic ignored 4 KiB chunks. Rerun [the comparison](demo_rustic_vs_borg.sh) once effective sizes match. Then assess a public streaming entry point for `ReadSource`. Recheck packed S3 objects at Borg 2 release.
