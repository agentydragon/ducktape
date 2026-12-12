"""Pick the next areas for a long-running repository goal, and say when to stop.

A goal's passes are recorded as `goal-pass: {json}` lines (see README.md § The ledger). This tool
reads them, compares each swept area with HEAD, and prints which (area, lens) pairs are worth a
pass now: never-swept areas first, largest first, then swept areas by lines changed since their
sweep. Areas unchanged since their last pass are skipped, which is where repeated runs waste
the most tokens. It also prints the review backpressure (open PRs carrying the goal's label).
"""

import argparse
import json
import subprocess
from collections import Counter
from collections.abc import Iterable, Sequence
from dataclasses import dataclass
from pathlib import Path

LEDGER_PREFIX = "goal-pass:"


@dataclass(frozen=True)
class Pass:
    area: str
    lens: str
    sha: str
    found: int


@dataclass(frozen=True)
class Candidate:
    area: str
    lens: str
    files: int
    changed_lines: int | None
    """Lines changed in the area since its last pass; None when never swept."""


def parse_ledger(text: str) -> list[Pass]:
    passes = []
    for line in text.splitlines():
        stripped = line.strip()
        if stripped.startswith(LEDGER_PREFIX):
            entry = json.loads(stripped.removeprefix(LEDGER_PREFIX))
            passes.append(Pass(area=entry["area"], lens=entry["lens"], sha=entry["sha"], found=entry["found"]))
    return passes


def area_of(path: str, depth: int) -> str:
    parts = Path(path).parent.parts[:depth]
    return "/".join(parts) if parts else "."


def area_sizes(paths: Iterable[str], depth: int) -> Counter[str]:
    return Counter(area_of(p, depth) for p in paths)


def rank(
    sizes: Counter[str], lenses: Sequence[str], latest: dict[tuple[str, str], Pass], churn: dict[tuple[str, str], int]
) -> list[Candidate]:
    candidates = []
    for area, files in sizes.items():
        for lens in lenses:
            key = (area, lens)
            if key not in latest:
                candidates.append(Candidate(area=area, lens=lens, files=files, changed_lines=None))
            elif churn[key] > 0:
                candidates.append(Candidate(area=area, lens=lens, files=files, changed_lines=churn[key]))
    # Never-swept first (largest first), then most-changed since the last pass.
    return sorted(candidates, key=lambda c: (c.changed_lines is not None, -(c.changed_lines or c.files)))


def git(repo: Path, *args: str) -> str:
    return subprocess.run(["git", "-C", str(repo), *args], check=True, capture_output=True, text=True).stdout


def changed_lines_since(repo: Path, sha: str, area: str) -> int:
    pathspec = "." if area == "." else area
    numstat = git(repo, "diff", "--numstat", sha, "HEAD", "--", pathspec)
    # Binary files report "-" for both counts.
    return sum(int(a) + int(d) for a, d, _ in (line.split("\t", 2) for line in numstat.splitlines()) if a != "-")


def fetch_issue_comments(repo_slug: str, issue: int) -> str:
    bodies: list[str] = []
    page = 1
    while True:
        out = subprocess.run(
            ["gh", "api", f"repos/{repo_slug}/issues/{issue}/comments?per_page=100&page={page}", "--jq", ".[].body"],
            check=True,
            capture_output=True,
            text=True,
        ).stdout
        if not out.strip():
            return "\n".join(bodies)
        bodies.append(out)
        page += 1


def open_pr_count(repo_slug: str, label: str) -> int:
    out = subprocess.run(
        [
            "gh",
            "api",
            "-X",
            "GET",
            "search/issues",
            "-f",
            f"q=repo:{repo_slug} is:pr is:open label:{label}",
            "--jq",
            ".total_count",
        ],
        check=True,
        capture_output=True,
        text=True,
    ).stdout
    return int(out)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--repo", type=Path, default=Path.cwd(), help="Checkout to measure (HEAD is compared).")
    ledger = parser.add_mutually_exclusive_group(required=True)
    ledger.add_argument("--ledger-file", type=Path)
    ledger.add_argument("--ledger-issue", type=int, help="GitHub issue whose comments hold the ledger.")
    parser.add_argument("--repo-slug", default="agentydragon/ducktape")
    parser.add_argument("--lens", action="append", required=True, help="Repeatable, e.g. dead-code, stale-docs.")
    parser.add_argument("--depth", type=int, default=2, help="Path components that name an area.")
    parser.add_argument("--limit", type=int, default=10)
    parser.add_argument("--label", help="GitHub label of the goal's PRs; enables the backpressure check.")
    parser.add_argument("--max-open", type=int, default=10, help="Open PRs at which to stop opening more.")
    args = parser.parse_args()

    text = (
        args.ledger_file.read_text()
        if args.ledger_file
        else fetch_issue_comments(repo_slug=args.repo_slug, issue=args.ledger_issue)
    )
    passes = parse_ledger(text)
    latest = {(p.area, p.lens): p for p in passes}
    churn = {key: changed_lines_since(repo=args.repo, sha=p.sha, area=p.area) for key, p in latest.items()}
    sizes = area_sizes(paths=git(args.repo, "ls-files").splitlines(), depth=args.depth)

    if args.label:
        open_prs = open_pr_count(repo_slug=args.repo_slug, label=args.label)
        verdict = "STOP opening PRs; drive open ones to merge" if open_prs >= args.max_open else "ok"
        print(f"backpressure: {open_prs=} max_open={args.max_open} -> {verdict}")
    recent = [p.found for p in passes[-5:]]
    if len(recent) == 5 and not any(recent):
        print("yield: last 5 passes found nothing; stop unless the frontier below shows real churn")

    candidates = rank(sizes=sizes, lenses=args.lens, latest=latest, churn=churn)
    print(f"frontier: {len(candidates)} candidates, {len(latest)} (area, lens) pairs swept")
    for c in candidates[: args.limit]:
        why = f"never swept, {c.files} files" if c.changed_lines is None else f"{c.changed_lines} lines changed"
        print(f"  {c.area}  [{c.lens}]  {why}")


if __name__ == "__main__":
    main()
