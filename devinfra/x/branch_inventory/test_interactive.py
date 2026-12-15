from __future__ import annotations

from pathlib import Path

import pytest
import pytest_bazel

from devinfra.x.branch_inventory.interactive import confirm_selection, edit_selection


def candidate(name: str, sha: str) -> dict:
    return {"branch": name, "sha": sha, "reasons": ["closed_pr_exact_tip"], "closed_prs": []}


def editor(tmp_path: Path, script: str) -> str:
    path = tmp_path / "editor.sh"
    path.write_text("#!/bin/sh\n" + script + "\n")
    path.chmod(0o755)
    return str(path)


def test_editor_removes_or_comments_entries_and_preserves_original_evidence(tmp_path: Path) -> None:
    candidates = [candidate("keep-for-deletion", "a" * 40), candidate("retain", "b" * 40)]
    command = editor(tmp_path, "sed -i 's/^delete[[:space:]]retain/# delete retain/' \"$1\"")
    assert edit_selection(candidates, command, tmp_path) == [candidates[0]]


def test_editor_groups_each_branch_by_reason(tmp_path: Path) -> None:
    ancestor = {**candidate("landed", "a" * 40), "reasons": ["ancestor_of_default", "closed_pr_exact_tip"]}
    closed = candidate("closed", "b" * 40)
    captured = tmp_path / "captured.txt"
    command = editor(tmp_path, f'cp "$1" "{captured}"')
    assert edit_selection([closed, ancestor], command, tmp_path) == [ancestor, closed]
    text = captured.read_text()
    assert text.index("# Already in the default branch's history") < text.index("delete\tlanded")
    assert (
        text.index("delete\tlanded") < text.index("# Exact tip of a closed, unmerged PR") < text.index("delete\tclosed")
    )
    assert text.count("delete\tlanded") == 1


def test_editor_shows_local_branch_status(tmp_path: Path) -> None:
    candidates = [{**candidate("local-match", "a" * 40), "local_status": "matching"}]
    captured = tmp_path / "captured.txt"
    command = editor(tmp_path, f'cp "$1" "{captured}"')
    assert edit_selection(candidates, command, tmp_path) == candidates
    assert "local=matching" in captured.read_text()


def test_editor_can_cancel_or_clear_selection(tmp_path: Path) -> None:
    candidates = [candidate("topic", "a" * 40)]
    assert edit_selection(candidates, "false", tmp_path) is None
    command = editor(tmp_path, ': > "$1"')
    assert edit_selection(candidates, command, tmp_path) == []


def test_editor_rejects_added_modified_or_duplicate_refs(tmp_path: Path) -> None:
    candidates = [candidate("topic", "a" * 40)]
    for command in (
        'echo "delete other aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" >> "$1"',
        "sed -i 's/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb/' \"$1\"",
        'line=$(sed -n \'/^delete/{p;q;}\' "$1"); printf \'%s\\n\' "$line" >> "$1"',
    ):
        with pytest.raises(ValueError, match="unknown, modified or duplicate"):
            edit_selection(candidates, editor(tmp_path, command), tmp_path)


def test_confirmation_requires_exact_count_and_rejects_eof(monkeypatch: pytest.MonkeyPatch) -> None:
    selected = [candidate("topic", "a" * 40)]
    monkeypatch.setattr("builtins.input", lambda prompt: "yes")
    assert not confirm_selection(selected)
    monkeypatch.setattr("builtins.input", lambda prompt: "delete 1")
    assert confirm_selection(selected)

    def eof(prompt: str) -> str:
        raise EOFError

    monkeypatch.setattr("builtins.input", eof)
    assert not confirm_selection(selected)
    assert not confirm_selection([])


if __name__ == "__main__":
    pytest_bazel.main()
