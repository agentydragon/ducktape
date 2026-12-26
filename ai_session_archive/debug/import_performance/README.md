# Transcript publication cost

2026-11-10 · [Import algorithm](../../README.md#progress-and-retry) ·
[RBE run](https://app.buildbuddy.io/invocation/422e78ea-ac18-412b-ae36-6ca9365eaa89)

[Postgres fixture](../../test_file_batches.py) repeats one short valid line,
then appends one distinct record. `cProfile` covers
[`publish_file_version`](../../file_publication.py) including commit.
Production HDD latency and end-to-end throughput unmeasured.

| Capture                     | Staged mappings | Cumulative publication time |
| --------------------------- | --------------: | --------------------------: |
| Initial 50,000 records      |          50,000 |                     0.462 s |
| Same prefix plus one record |               1 |                     0.014 s |

Growing case asserts zero staged mappings through 100 batches, one after
the last. Parsing, byte checks, parent reads and progress writes still
scale with file length. Only the divergent suffix usually needs publication
and cleanup. Checkpoints or parent changes can copy all mappings at once.

```sh
bbr test //ai_session_archive:test_file_batches
bbapi artifact cat <invocation-id> test_file_batches/test.outputs/publication-50000.txt
bbapi artifact cat <invocation-id> test_file_batches/test.outputs/publication-growing-50001.txt
```

## Restic integration timeout

[Truncation and deletion](../../test_initial_import.py)
[timed out](https://app.buildbuddy.io/invocation/9247deb5-fb51-484c-a395-4ead46e3f808)
at 60.4 s. Image loads took 25.4 s for Postgres and 0.9 s for Ryuk,
Postgres startup 4.9 s. The run above passed at 57.7 s with the same
timeout. Its 40 s stack showed Restic diff, which finished. The failed
run’s final operation remains unknown.
