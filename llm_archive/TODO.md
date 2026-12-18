# TODO

- **Backlog run and schedule:** [PLAN.md](PLAN.md).
- **Consider an S3-native repository.** The Borg repository lives on PVC `langfuse/langfuse-archive` because Borg 1.x writes only to a filesystem or SSH. Candidates and criteria: [docs/design.md](docs/design.md) § Alternatives with S3 repositories.
  - **rustic:** 0.11.4 `backup` ignored the repository's 4 KiB chunk size (measured 4.3–4.5×, [docs/design.md](docs/design.md) § Alternatives). Find out why (bug or usage), rerun [`demo_rustic_vs_borg.sh`](demo_rustic_vs_borg.sh) once it chunks at 4 KiB; only then the streaming question (rustic_core has no public backup entry point taking a `ReadSource`).
  - **Borg 2.0:** revisit at its release; packed objects are on master only (2026-12-18).
- **Consider standard boto pieces for read limiting.** `object_store.py` hand-rolls `RateLimiter` (bytes, GETs) and the ordered read-ahead pool. Check whether one shared `s3transfer` `TransferManager` (`TransferConfig(max_bandwidth=…, max_concurrency=…)`) could replace them. Things to settle first: `TransferManager` isn't boto3's stable public API; per-call `download_fileobj` limits each call, not the total; it sends a `HeadObject` per object unless the listed size is supplied (a subscriber); it has no requests-per-second cap; bodies must still reach the tar stream in listing order.
