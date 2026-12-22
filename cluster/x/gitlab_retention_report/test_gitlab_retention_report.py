from datetime import UTC, datetime
from pathlib import Path

import pytest
import pytest_bazel

from cluster.x.gitlab_retention_report.gitlab_retention_report import (
    WORKLOADS,
    Protection,
    classify_shape,
    make_report,
    markdown,
    scan_repo,
    scan_workloads,
)
from testing.git_repo import git, init_git_repo

NOW = datetime(2026, 11, 8, tzinfo=UTC)
OLD = int(datetime(2026, 1, 1, tzinfo=UTC).timestamp())
DIGEST = "sha256:" + "a" * 64


@pytest.mark.parametrize(
    ("version", "shape"),
    [
        ("devel-20261108205121-bb2dec0", "dated-devel"),
        ("main-20261102120000-1234567", "dated-main"),
        ("4141-merge-20260726004042-1234567", "pr-merge"),
        (DIGEST, "digest"),
        ("1234567", "bare-hash"),
        ("latest", "latest"),
        ("v1.61.1-noble", "unrecognized"),
    ],
)
def test_classify_shape(version: str, shape: str) -> None:
    assert classify_shape(version) == shape


def test_git_scan_protects_committed_and_rolled_back_references(tmp_path: Path) -> None:
    init_git_repo(tmp_path)
    git(tmp_path, "remote", "add", "origin", "https://git.example.test/fixtures/repo.git")
    pins = tmp_path / "pins.yaml"
    pins.write_text(f"digest: {DIGEST}\n")
    git(tmp_path, "add", pins.name)
    git(tmp_path, "commit", "-qm", "initial digest")
    tag = "devel-20260102000000-1234567"
    pins.write_text(f"newTag: {tag}\nimage: registry-gitlab.allegedly.works/fixture/image:stable\n")
    git(tmp_path, "commit", "-qam", "replace digest")

    protection = Protection()
    source = scan_repo(str(tmp_path), rollback_days=1, protection=protection)
    revision = source["revision"][:12]
    assert f"git:{tmp_path.name}:{revision}:pins.yaml:1" in protection.tokens[tag]
    assert f"git:{tmp_path.name}:{revision}:pins.yaml:2" in protection.references["fixture/image:stable"]
    assert protection.tokens[DIGEST] == {f"rollback:{tmp_path.name}:{revision}:1d"}


IMAGE = "agentydragon/ducktape/tool"
TAG = "devel-20260101000000-1234567"


def _snapshot() -> dict:
    # Image index 1 references child 2. Blob 10 is shared with another
    # project. An untagged artifact (4) has manifest 5 as its subject.
    other = "agentydragon/ducktape-other/tool"
    return {
        "captured_at": NOW.isoformat(),
        "tags": [
            {"id": 1, "image": IMAGE, "version": TAG, "manifest": 1, "created": OLD},
            {"id": 2, "image": other, "version": TAG.replace("1234567", "7654321"), "manifest": 3, "created": OLD},
        ],
        "manifests": [
            [1, IMAGE, "01" + "1" * 64, None],
            [2, IMAGE, "01" + "a" * 64, None],
            [3, other, "01" + "3" * 64, None],
            [4, IMAGE, "01" + "4" * 64, 5],
            [5, IMAGE, "01" + "5" * 64, None],
        ],
        "children": [[1, 2]],
        "files": [[2, 10], [2, 11], [2, 11], [2, 12], [3, 10], [5, 12]],
        "blobs": [[10, 100], [11, 20], [12, 3], [13, 7]],
    }


def test_shared_and_untagged_blobs() -> None:
    report = make_report(_snapshot(), Protection(), project="agentydragon/ducktape", keep=0, days=0, now=NOW)
    assert {v["id"] for v in report["versions"] if v["candidate"]} == {1}
    assert report["summary"]["candidate_unique_blob_bytes"] == 20
    assert report["summary"]["already_unreferenced_blob_bytes"] == 7
    assert next(v for v in report["versions"] if v["id"] == 1)["referenced_bytes"] == 123
    assert report["out_of_policy"][0]["exclusive_bytes"] == 0
    assert "GitLab retention report" in markdown(
        report | {"repos": [], "rollback_days": 0, "workload_counts": {}, "flux_sources": []}
    )


@pytest.mark.parametrize(("keep", "days", "token"), [(1, 0, ""), (0, 365, ""), (0, 0, TAG), (0, 0, DIGEST)])
def test_protected_tags(keep: int, days: int, token: str) -> None:
    protection = Protection()
    protection.scan(token, "live:fixture")
    report = make_report(_snapshot(), protection, project="agentydragon/ducktape", keep=keep, days=days, now=NOW)
    assert report["summary"]["candidate_versions"] == 0


def test_inactive_provider_revision_protects_an_old_tag() -> None:
    assert "providerrevisions.pkg.crossplane.io" in WORKLOADS.split(",")
    revision = {
        "kind": "ProviderRevision",
        "metadata": {"name": "provider-old"},
        "spec": {"desiredState": "Inactive", "image": f"registry-gitlab.allegedly.works/{IMAGE}:{TAG}"},
    }
    protection = Protection()
    scan_workloads({"items": [revision]}, protection)
    report = make_report(_snapshot(), protection, project="agentydragon/ducktape", keep=0, days=0, now=NOW)
    assert report["summary"]["candidate_versions"] == 0
    assert next(v for v in report["versions"] if v["id"] == 1)["reasons"] == ["live:ProviderRevision:/provider-old"]


def test_retained_alias_pins_index() -> None:
    snapshot = _snapshot()
    snapshot["tags"].append(dict(snapshot["tags"][0], id=3, version="weird-tag"))
    report = make_report(snapshot, Protection(), project="agentydragon/ducktape", keep=0, days=0, now=NOW)
    assert report["summary"]["candidate_versions"] == 1
    assert report["summary"]["candidate_unique_blob_bytes"] == 0
    assert next(v for v in report["images"] if v["image"] == IMAGE)["reclaimable_alone_bytes"] == 0
    assert "unrecognized" in {g["shape"] for g in report["out_of_policy"]}


def test_unknown_blob_fails_snapshot() -> None:
    snapshot = _snapshot()
    snapshot["files"].append([1, None])
    with pytest.raises(ValueError, match="Unknown manifest or blob"):
        make_report(snapshot, Protection(), project="agentydragon/ducktape", keep=0, days=0, now=NOW)


if __name__ == "__main__":
    pytest_bazel.main()
