# Compare mismatched SeaweedFS replicas

Use this read-only check when [the orphan runbook](../../cluster/docs/runbooks/seaweedfs_orphan_chunks.md) finds different indexes on a replicated volume. Equal counts can hide a live key that exists on only one server. Compare the actual key sets against the filer and the age-filtered orphan report.

## Capture a snapshot

Use the SeaweedFS 4.55 standard build (four-byte offsets) and an empty private directory on ephemeral storage. The shell must support pipefail. Set `MASTER` and `FILER` to the same endpoints used for maintenance. Pass only normal two-replica volumes. Check the current layout and collection before starting.

```sh
sh /path/to/capture.sh 101,102
```

The script runs a full filer traversal, including paths outside the selected collections. It keeps hard links to the temporary index and reference files while fsck runs. The report contains only the orphan groups. The retained files include private paths and cookies. Keep them local, discard the entire directory after use and never commit it.

Only use a successful capture. A disappearing volume server, unresolved manifest, short traversal that finishes before the hard links are made, or incomplete report can invalidate a snapshot. Start over in a fresh directory after a failure.

## Compare

From the repository root, point the binary at the capture directory and the same IDs.

```sh
bb run //debug/seaweedfs_reconciliation:audit -- "$snapshot" 101 102
```

- `missing_one` and `missing_both` count distinct referenced keys absent from one or both indexes. Investigate readability before considering a repair.
- `size_conflicts` counts shared keys with different indexed sizes. Matching sizes do not establish matching contents.
- `orphan_left` and `orphan_right` count exclusive unreferenced keys, ordered by replica filename. `orphan_both` counts unreferenced keys shared by both replicas.
- `matches_fsck` requires exact per-replica equality with the five-hour orphan report. Recent unreferenced writes can make this false. The digest covers the union of unreferenced keys within a volume for comparison across runs.
- `one_sided` means all differences are unreferenced keys on one side, with no shared orphans, missing references or size conflicts. Check `matches_fsck` separately.

The indexes and filer traversal are not an atomic snapshot. These results alone cannot authorize a deletion. Recheck placement, counts, available space and references before maintenance. Never overwrite one replica from the other based on these counts.
