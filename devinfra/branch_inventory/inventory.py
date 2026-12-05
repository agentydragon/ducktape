"""Snapshot and classify GitHub branches without changing the source checkout."""

from __future__ import annotations

import argparse
import concurrent.futures
import datetime as dt
import itertools
import json
import subprocess
import sys
import tempfile
from collections import Counter, defaultdict
from pathlib import Path
from urllib.parse import quote


def run(*args: str, cwd: Path | None = None) -> str:
    return subprocess.run(args, cwd=cwd, check=True, stdout=subprocess.PIPE, text=True).stdout


def pages(endpoint: str) -> list[dict]:
    return [item for page in json.loads(run("gh", "api", "--paginate", "--slurp", endpoint)) for item in page]


def pr_history(slug: str, names: list[str]) -> dict[str, list[dict]]:
    owner, repository = slug.split("/", 1)
    histories = {}
    for batch in itertools.batched(names, 50, strict=False):
        fields = " ".join(
            f"b{i}: pullRequests(headRefName: {json.dumps(name)}, first: 5, "
            "orderBy: {field: UPDATED_AT, direction: DESC}) "
            "{ nodes { number state url baseRefName headRefOid headRepository { nameWithOwner } } }"
            for i, name in enumerate(batch)
        )
        query = f"query {{ repository(owner: {json.dumps(owner)}, name: {json.dumps(repository)}) {{ {fields} }} }}"
        result = json.loads(run("gh", "api", "graphql", "-f", f"query={query}"))
        if result.get("errors") or not result.get("data", {}).get("repository"):
            raise ValueError(f"GitHub PR history query failed: {result.get('errors')}")
        data = result["data"]["repository"]
        for i, name in enumerate(batch):
            histories[name] = [
                node
                for node in data[f"b{i}"]["nodes"]
                if node["headRepository"] and node["headRepository"]["nameWithOwner"].casefold() == slug.casefold()
            ]
    return histories


def patch_equivalent(repo: Path, base: str, sha: str) -> bool:
    # git cherry ignores merge commits; never claim full coverage when one is present.
    if run("git", "rev-list", "--merges", f"{base}..{sha}", cwd=repo).strip():
        return False
    patches = run("git", "cherry", base, sha, cwd=repo).splitlines()
    return bool(patches) and all(line.startswith("- ") for line in patches)


def classify(
    repo: Path,
    slug: str,
    default: str,
    protected: set[str],
    prs: list[dict],
    *,
    check_patches: bool,
    workers: int,
    check_history: bool = False,
) -> dict:
    ref_lines = run(
        "git",
        "for-each-ref",
        "--format=%(refname:strip=2)%09%(objectname)%09%(committerdate:iso-strict)",
        "refs/heads/",
        cwd=repo,
    ).splitlines()
    refs = {name: (sha, date) for name, sha, date in (line.split("\t", 2) for line in ref_lines)}
    if default not in refs:
        raise ValueError(f"default branch {default!r} was absent from the Git snapshot")
    base = refs[default][0]
    merged = set(
        run(
            "git", "for-each-ref", f"--merged={base}", "--format=%(refname:strip=2)", "refs/heads/", cwd=repo
        ).splitlines()
    )
    open_prs: dict[str, list[dict]] = defaultdict(list)
    for pr in prs:
        head = pr["head"]
        if head.get("repo") and head["repo"]["full_name"].casefold() == slug.casefold():
            open_prs[head["ref"]].append({"number": pr["number"], "url": pr["html_url"], "head_sha": head["sha"]})
    groups: dict[str, list[str]] = defaultdict(list)
    for name, (sha, _) in refs.items():
        groups[sha].append(name)

    histories = pr_history(slug, sorted(refs)) if check_history else {}

    patch_matches: set[str] = set()
    eligible = {
        name: sha
        for name, (sha, _) in refs.items()
        if name != default and name not in protected and name not in open_prs and name not in merged
    }
    if check_patches:
        with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as pool:
            futures = {pool.submit(patch_equivalent, repo, base, sha): name for name, sha in eligible.items()}
            for completed, future in enumerate(concurrent.futures.as_completed(futures), start=1):
                if future.result():
                    patch_matches.add(futures[future])
                if completed % 100 == 0:
                    print(f"Compared patches for {completed}/{len(futures)} branches", file=sys.stderr)

    rows = []
    for name, (sha, date) in sorted(refs.items()):
        history = histories.get(name, [])
        exact_default_prs = [pr for pr in history if pr["headRefOid"] == sha and pr["baseRefName"] == default]
        if name == default:
            category = "default"
        elif name in protected:
            category = "protected"
        elif name in open_prs:
            category = "open_pr"
        elif name in merged:
            category = "ancestor_of_default"
        elif name in patch_matches:
            category = "patch_equivalent"
        elif any(pr["state"] == "MERGED" for pr in exact_default_prs):
            category = "merged_pr_exact_tip"
        elif any(pr["state"] == "CLOSED" for pr in exact_default_prs):
            category = "closed_pr_exact_tip"
        else:
            category = "review"
        rows.append(
            {
                "branch": name,
                "sha": sha,
                "committed_at": date,
                "category": category,
                "compare_url": f"https://github.com/{slug}/compare/{quote(default, safe='')}...{quote(name, safe='')}",
                "open_prs": open_prs.get(name, []),
                "recent_pr_history": history,
                "same_tip_as": sorted(other for other in groups[sha] if other != name),
            }
        )
    return {
        "repository": slug,
        "default_branch": default,
        "default_sha": base,
        "generated_at": dt.datetime.now(dt.UTC).isoformat(),
        "patch_equivalence_checked": check_patches,
        "recent_pr_history_checked": check_history,
        "counts": dict(sorted(Counter(row["category"] for row in rows).items())),
        "branches": rows,
    }


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--remote", default="origin", help="Git remote to inventory (default: origin)")
    parser.add_argument("--repo", help="GitHub owner/repo; defaults to gh's repository for this checkout")
    parser.add_argument("--output", type=Path, required=True, help="Path for the JSON inventory")
    parser.add_argument(
        "--patch-equivalence", action="store_true", help="also compare individual commits by patch ID (slower)"
    )
    parser.add_argument("--pr-history", action="store_true", help="look up up to five recent PRs per branch")
    parser.add_argument("--workers", type=int, default=4, help="parallel patch comparisons (default: 4)")
    args = parser.parse_args()
    if args.workers < 1:
        parser.error("--workers must be positive")
    remote_url = run("git", "remote", "get-url", args.remote).strip()
    slug = json.loads(run("gh", "repo", "view", remote_url, "--json", "nameWithOwner"))["nameWithOwner"]
    if args.repo and args.repo.casefold() != slug.casefold():
        parser.error(f"--repo {args.repo!r} does not match remote repository {slug!r}")
    metadata = json.loads(run("gh", "api", f"repos/{slug}"))
    common = Path(run("git", "rev-parse", "--path-format=absolute", "--git-common-dir").strip())
    if (common / "shallow").exists():
        raise ValueError("shallow repositories cannot establish branch ancestry reliably")
    scratch = Path(tempfile.gettempdir()) / "agents" / dt.date.today().strftime("%Y_%m_%d") / "branch-inventory"
    scratch.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=scratch, prefix="snapshot-") as temporary:
        repo = Path(temporary)
        run("git", "init", "--bare", "--quiet", str(repo))
        (repo / "objects/info/alternates").write_text(f"{common / 'objects'}\n")
        print("Fetching remote branch heads into a temporary repository...", file=sys.stderr)
        run(
            "git",
            "fetch",
            "--quiet",
            "--no-tags",
            "--no-write-fetch-head",
            remote_url,
            "+refs/heads/*:refs/heads/*",
            cwd=repo,
        )
        print("Fetching protected branches and open pull requests...", file=sys.stderr)
        protected = {branch["name"] for branch in pages(f"repos/{slug}/branches?protected=true&per_page=100")}
        prs = pages(f"repos/{slug}/pulls?state=open&per_page=100")
        print("Classifying branch snapshots...", file=sys.stderr)
        report = classify(
            repo,
            slug,
            metadata["default_branch"],
            protected,
            prs,
            check_patches=args.patch_equivalence,
            workers=args.workers,
            check_history=args.pr_history,
        )
    args.output.write_text(json.dumps(report, indent=2) + "\n")
    print(f"{sum(report['counts'].values())} branches: {report['counts']}", file=sys.stderr)
    print(f"Inventory written to {args.output}", file=sys.stderr)


if __name__ == "__main__":
    main()
