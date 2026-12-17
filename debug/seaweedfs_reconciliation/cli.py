"""Read-only audit of a completed SeaweedFS volume.fsck snapshot."""

import argparse
import json
from pathlib import Path

from debug.seaweedfs_reconciliation.reconcile import compare, fingerprint, read_report, snapshot, verify_report


def audit(directory: Path, volumes: list[int]) -> list[dict[str, int | str | bool]]:
    if not volumes or any(v <= 0 for v in volumes) or len(set(volumes)) != len(volumes):
        raise ValueError("expected distinct positive volume IDs")
    with (directory / "report").open() as stream:
        report = read_report(iter(stream))
    results: list[dict[str, int | str | bool]] = []
    for volume in volumes:
        indexes, refs = snapshot(directory / "retained", volume)
        left, right = indexes.values()
        group = compare(left, right, refs)
        keys = group.orphan_left | group.orphan_right | group.orphan_both
        results.append(
            {
                "volume": volume,
                "referenced": len(refs),
                "missing_both": len(group.missing_both),
                "missing_one": len(group.referenced_once),
                "orphan_left": len(group.orphan_left),
                "orphan_right": len(group.orphan_right),
                "orphan_both": len(group.orphan_both),
                "size_conflicts": len(group.size_conflicts),
                "one_sided": group.one_sided,
                "matches_fsck": verify_report(indexes, refs, report, volume),
                "orphan_keys_sha256": fingerprint(keys),
            }
        )
    return results


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("volumes", type=int, nargs="+")
    args = parser.parse_args()
    print(json.dumps(audit(args.directory, args.volumes), indent=2))
