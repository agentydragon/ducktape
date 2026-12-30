# Langfuse archive rollout

## After the backlog

1. Finish retiring [the legacy identity and credentials](../cluster/cdk8s/langfuse_archive.py) (`LEGACY_IDENTITY`).
2. Record coverage by UTC day, pending deletions, whole-repository `borg info` and PVC usage with the [measurements](docs/design.md#measurements). Recalculate daily growth and headroom using deduplicated and compressed sizes. Verify a [restore](README.md#restore) and compare deletion volume with [physical space reclaimed](../cluster/docs/piraeus.md#seaweedfs-hdd-space-reclamation).

## Later decisions

- Review [ClickHouse retention](https://github.com/agentydragon/ducktape/issues/15330) and an offsite copy on Atlas. Check retry, replay and trace needs before changing retention.
- [S3 repositories](docs/design.md#alternatives-with-s3-repositories) — explain why rustic ignored 4 KiB chunks. Rerun [the comparison](demo_rustic_vs_borg.sh) once effective sizes match. Then assess a public streaming entry point for `ReadSource`. Recheck packed S3 objects at Borg 2 release.
