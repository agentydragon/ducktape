import io

import pytest
import pytest_bazel

from debug.seaweedfs_reconciliation.reconcile import (
    HEADER,
    INDEX,
    LENGTH,
    compare,
    live_index,
    read_report,
    references,
    verify_report,
)


def test_last_write_wins() -> None:
    rows = [(1, 2, 3), (1, 4, -1), (2, 1, -1), (2, 3, 0), (3, 4, 7), (3, 0, 5)]
    assert live_index(b"".join(INDEX.pack(*row) for row in rows)) == {2: 0}
    with pytest.raises(ValueError, match="truncated"):
        live_index(b"x")


def test_references() -> None:
    row = HEADER.pack(9, 2, 2) + b"/a" + LENGTH.pack(2) + b"id"
    assert list(references(io.BytesIO(row * 2))) == [(9, 2, b"/a")] * 2
    for n in range(1, len(row)):
        with pytest.raises(ValueError, match="truncated"):
            list(references(io.BytesIO(row[:n])))


def test_equal_counts_can_hide_missing_data() -> None:
    result = compare({1: 2, 2: 3, 4: 4}, {1: 2, 3: 3, 4: 5}, {1, 3, 5})
    assert result.referenced_once == {3}
    assert result.missing_both == {5}
    assert result.orphan_left == {2}
    assert result.orphan_right == set()
    assert result.orphan_both == result.size_conflicts == {4}
    assert not result.one_sided


def test_only_one_sided_orphans() -> None:
    assert compare({1: 2}, {1: 2, 2: 3}, {1}).one_sided
    assert not compare({1: 2}, {1: 2}, {1}).one_sided
    assert not compare({1: 2, 3: 3}, {1: 2, 2: 3}, {1}).one_sided


def test_report_matches_identity_and_replica() -> None:
    lines = ["dataNode:a volume:7 orphan:1 4B", "loki:7,0a00000000"]
    report = read_report(iter(lines))
    assert verify_report({"a": {10: 4}, "b": {}}, set(), report, 7)
    assert not verify_report({"a": {11: 4}, "b": {}}, set(), report, 7)
    assert not verify_report({"a": {}, "b": {10: 4}}, set(), report, 7)
    assert not verify_report({"a": {10: 4}, "b": {}}, {10}, report, 7)
    with pytest.raises(ValueError, match="unexpected"):
        read_report(iter(lines[:1]))


if __name__ == "__main__":
    pytest_bazel.main()
