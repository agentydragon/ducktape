import subprocess
from collections import Counter
from pathlib import Path

import pytest
import pytest_bazel

from x.goals.frontier import Pass, area_sizes, changed_lines_since, parse_ledger, rank


def test_parse_ledger_reads_only_pass_lines() -> None:
    text = """Pass over cluster docs.
    goal-pass: {"area": "cluster/docs", "lens": "stale-docs", "sha": "abc123", "found": 2, "prs": [7]}
    Unrelated comment text.
    """
    assert parse_ledger(text) == [Pass(area="cluster/docs", lens="stale-docs", sha="abc123", found=2)]


def test_area_sizes_truncates_to_depth_and_names_root() -> None:
    sizes = area_sizes(paths=["README.md", "a/b/c/d.py", "a/b/e.py", "a/f.py"], depth=2)
    assert sizes == Counter({".": 1, "a/b": 2, "a": 1})


def test_rank_puts_unswept_first_and_skips_unchanged() -> None:
    sizes = Counter({"big": 50, "small": 5, "swept_changed": 9, "swept_quiet": 9})
    latest = {
        ("swept_changed", "dead-code"): Pass(area="swept_changed", lens="dead-code", sha="s", found=1),
        ("swept_quiet", "dead-code"): Pass(area="swept_quiet", lens="dead-code", sha="s", found=0),
    }
    churn = {("swept_changed", "dead-code"): 120, ("swept_quiet", "dead-code"): 0}
    ranked = rank(sizes=sizes, lenses=["dead-code"], latest=latest, churn=churn)
    assert [c.area for c in ranked] == ["big", "small", "swept_changed"]


@pytest.fixture
def repo(tmp_path: Path) -> Path:
    def git(*args: str) -> None:
        subprocess.run(["git", "-C", str(tmp_path), *args], check=True, capture_output=True)

    git("init", "-q")
    git("config", "user.email", "test@example.invalid")
    git("config", "user.name", "Test")
    (tmp_path / "area").mkdir()
    (tmp_path / "area" / "f.txt").write_text("one\n")
    (tmp_path / "other.txt").write_text("x\n")
    git("add", ".")
    git("commit", "-qm", "base")
    (tmp_path / "area" / "f.txt").write_text("one\ntwo\nthree\n")
    (tmp_path / "other.txt").write_text("y\n")
    git("commit", "-qam", "change")
    return tmp_path


def test_changed_lines_since_counts_only_the_area(repo: Path) -> None:
    assert changed_lines_since(repo=repo, sha="HEAD~1", area="area") == 2
    assert changed_lines_since(repo=repo, sha="HEAD", area="area") == 0


if __name__ == "__main__":
    pytest_bazel.main()
