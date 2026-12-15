"""Review a branch cleanup selection in Git's configured editor."""

from __future__ import annotations

import subprocess
import tempfile
from pathlib import Path


def edit_selection(candidates: list[dict], editor: str, scratch: Path) -> list[dict] | None:
    """Return the selected original candidates, or None when the editor cancels."""
    original = {item["branch"]: item for item in candidates}
    lines = [
        "# Review branches to delete. Delete a line or prefix it with # to retain that branch.",
        "# Save and exit, then confirm the selected branches. Empty file or editor failure cancels.",
        "# Each line is: delete BRANCH SHA REASONS CLOSED_PR_URLS LOCAL_STATUS",
        "# You may reorder or remove entries; changing branch names or SHAs is rejected.",
        "# Closed PR branches can contain unique work.",
        "# A matching, unchecked-out local branch with the same name is also deleted after the GitHub ref.",
        "",
    ]
    groups = (
        ("ancestor_of_default", "Already in the default branch's history"),
        ("closed_pr_exact_tip", "Exact tip of a closed, unmerged PR"),
    )
    for reason, label in groups:
        lines.extend([f"# {label}", "# LOCAL shows the current same-named local branch status."])
        for candidate in candidates:
            primary = "ancestor_of_default" if "ancestor_of_default" in candidate["reasons"] else "closed_pr_exact_tip"
            if primary != reason:
                continue
            reasons = ",".join(candidate["reasons"])
            urls = ",".join(pr["url"] for pr in candidate["closed_prs"]) or "-"
            local_status = candidate.get("local_status", "unknown")
            lines.append(f"delete\t{candidate['branch']}\t{candidate['sha']}\t{reasons}\t{urls}\tlocal={local_status}")
        lines.append("")
    with tempfile.TemporaryDirectory(dir=scratch, prefix="review-") as directory:
        path = Path(directory) / "branches.txt"
        path.write_text("\n".join(lines) + "\n")
        # Git's editor configuration is a shell command, and may contain arguments or shell syntax.
        result = subprocess.run(["sh", "-c", f'{editor} "$@"', "branch-cleanup-editor", str(path)], check=False)
        if result.returncode != 0:
            return None
        edited = path.read_text()

    selected = []
    seen = set()
    for number, original_line in enumerate(edited.splitlines(), start=1):
        line = original_line.strip()
        if not line or line.startswith("#"):
            continue
        parts = line.split(maxsplit=4)
        if len(parts) < 3 or parts[0] != "delete":
            raise ValueError(f"line {number}: expected delete BRANCH SHA")
        name, sha = parts[1:3]
        if name not in original or original[name]["sha"] != sha or name in seen:
            raise ValueError(f"line {number}: unknown, modified or duplicate branch/SHA")
        selected.append(original[name])
        seen.add(name)
    return selected


def confirm_selection(selected: list[dict]) -> bool:
    if not selected:
        print("No branches selected; cancelled.")
        return False
    print(f"Selected {len(selected)} GitHub branches for deletion (matching local branches are also removed):")
    for candidate in selected:
        print(
            f"  {candidate['branch']} {candidate['sha']} ({', '.join(candidate['reasons'])}; local={candidate.get('local_status', 'unknown')})"
        )
    try:
        answer = input(f"Type 'delete {len(selected)}' to proceed, or anything else to cancel: ")
    except EOFError:
        return False
    return answer == f"delete {len(selected)}"
