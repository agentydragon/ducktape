from __future__ import annotations

import json
import subprocess
from pathlib import Path

import pytest
import pytest_bazel

from devinfra.x.branch_inventory.github import pr_history
from devinfra.x.branch_inventory.inventory import classify, parse_args, patch_equivalent


def git(repo: Path, *args: str) -> str:
    return subprocess.run(["git", *args], cwd=repo, check=True, capture_output=True, text=True).stdout.strip()


def test_default_is_interactive_and_preview_is_explicit(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr("sys.stdin.isatty", lambda: True)
    monkeypatch.setattr("sys.stdout.isatty", lambda: True)
    assert parse_args([]).interactive
    assert not parse_args(["--preview"]).interactive
    assert not parse_args(["--output", "preview.json"]).interactive
    assert not parse_args(["--apply", "preview.json", "--output", "results.json"]).interactive
    assert parse_args(["--preview"]).batch_size == 50
    with pytest.raises(SystemExit, match="2"):
        parse_args(["--preview", "--batch-size", "51"])

    monkeypatch.setattr("sys.stdin.isatty", lambda: False)
    with pytest.raises(SystemExit, match="2"):
        parse_args([])
    assert not parse_args(["--preview"]).interactive


def commit(repo: Path, file: str, contents: str, message: str) -> str:
    (repo / file).write_text(contents)
    git(repo, "add", file)
    git(repo, "commit", "-m", message)
    return git(repo, "rev-parse", "HEAD")


def test_inventory_classifies_actual_history_and_open_pr_heads(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    git(tmp_path, "init", "-b", "devel")
    git(tmp_path, "config", "user.email", "test@example.com")
    git(tmp_path, "config", "user.name", "Test")
    initial = commit(tmp_path, "base", "base", "base")
    git(tmp_path, "branch", "already-landed")
    git(tmp_path, "switch", "-c", "cherry-original")
    patch = commit(tmp_path, "feature", "content", "feature")
    git(tmp_path, "switch", "devel")
    commit(tmp_path, "unrelated", "other", "unrelated")
    git(tmp_path, "cherry-pick", patch)
    git(tmp_path, "switch", "-c", "review", initial)
    commit(tmp_path, "other", "unmerged", "unmerged")
    git(tmp_path, "branch", "duplicate")
    git(tmp_path, "branch", "active")
    git(tmp_path, "branch", "protected")
    git(tmp_path, "branch", "merged-pr")
    git(tmp_path, "branch", "closed-pr")
    sha = git(tmp_path, "rev-parse", "HEAD")
    monkeypatch.setattr(
        "devinfra.x.branch_inventory.inventory.pr_history",
        lambda slug, names: {
            "merged-pr": [{"headRefOid": sha, "baseRefName": "devel", "state": "MERGED"}],
            "closed-pr": [{"headRefOid": sha, "baseRefName": "devel", "state": "CLOSED"}],
            "review": [{"headRefOid": "old", "baseRefName": "devel", "state": "MERGED"}],
        },
    )
    prs = [
        {
            "number": 1,
            "html_url": "https://example.test/1",
            "head": {"ref": "active", "sha": "old", "repo": {"full_name": "owner/repo"}},
        },
        {
            "number": 2,
            "html_url": "https://example.test/2",
            "head": {"ref": "review", "sha": "old", "repo": {"full_name": "fork/repo"}},
        },
    ]
    report = classify(
        tmp_path, "owner/repo", "devel", {"protected"}, prs, check_patches=True, workers=2, check_history=True
    )
    rows = {row["branch"]: row for row in report["branches"]}
    assert {name: row["category"] for name, row in rows.items()} == {
        "active": "open_pr",
        "already-landed": "ancestor_of_default",
        "cherry-original": "patch_equivalent",
        "closed-pr": "closed_pr_exact_tip",
        "devel": "default",
        "duplicate": "review",
        "merged-pr": "merged_pr_exact_tip",
        "protected": "protected",
        "review": "review",
    }
    assert rows["active"]["open_prs"][0]["number"] == 1
    assert set(rows["review"]["same_tip_as"]) == {"active", "closed-pr", "duplicate", "merged-pr", "protected"}
    assert sum(report["counts"].values()) == len(rows)


def test_patch_equivalence_does_not_ignore_unique_merges(tmp_path: Path) -> None:
    git(tmp_path, "init", "-b", "devel")
    git(tmp_path, "config", "user.email", "test@example.com")
    git(tmp_path, "config", "user.name", "Test")
    commit(tmp_path, "base", "base", "base")
    git(tmp_path, "switch", "-c", "side")
    commit(tmp_path, "side", "side", "side")
    git(tmp_path, "switch", "devel")
    git(tmp_path, "merge", "--no-ff", "side", "-m", "merge")
    assert not patch_equivalent(tmp_path, "side", "devel")


def test_history_follows_pages_and_excludes_prs_from_forks(monkeypatch: pytest.MonkeyPatch) -> None:
    queries = []

    def gh(*args: str) -> str:
        queries.append(args[-1])
        first = len(queries) == 1
        nodes = [{"number": 1 if first else 2, "headRepository": {"nameWithOwner": "owner/repo"}}]
        if first:
            nodes.append({"number": 3, "headRepository": {"nameWithOwner": "fork/repo"}})
        return json.dumps(
            {
                "data": {
                    "repository": {
                        "b0": {
                            "nodes": nodes,
                            "pageInfo": {"hasNextPage": first, "endCursor": "next" if first else None},
                        }
                    }
                }
            }
        )

    monkeypatch.setattr("devinfra.x.branch_inventory.github.run", gh)
    assert [pr["number"] for pr in pr_history("owner/repo", ["topic"])["topic"]] == [1, 2]
    assert 'after: "next"' in queries[1]


if __name__ == "__main__":
    pytest_bazel.main()
