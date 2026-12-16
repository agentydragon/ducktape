# TODO

- **Consider an S3-native repository.** The Borg repository lives on PVC `langfuse/langfuse-archive` (`piraeus-hdd-2`) because Borg 1.x writes only to a filesystem or SSH. Revisit once one of these holds:
  - **Borg 2.0** is released: borgstore has `s3:` repositories. Check first whether it still stores one object per chunk; at our ~4 KiB chunks that would be tens of millions of tiny SeaweedFS objects.
  - **Kopia** (packs chunks into large S3 objects, configurable chunking) dedups the raw events comparably. It is unmeasured; restic managed only 2.6× on the same sample against Borg's ~11–50×.
