# TODO

- **Backlog run and schedule:** [PLAN.md](PLAN.md).
- **Consider an S3-native repository.** The Borg repository lives on PVC `langfuse/langfuse-archive` (`piraeus-hdd-2`) because Borg 1.x writes only to a filesystem or SSH. Revisit when **Borg 2.0** is released: borgstore has `s3:` repositories. Check first whether it still stores one object per chunk; at our ~4 KiB chunks that would be tens of millions of tiny SeaweedFS objects.
  - Ruled out: **Kopia** has native S3 and packed objects, but its smallest splitter (`DYNAMIC-128K-BUZHASH`) stored a 976 MB raw-event window at 11×, against Borg's 50× at ~4 KiB chunks (2026-12-16, Kopia 0.23.1). **restic** managed 2.6×.
