"""Snapshot and classify GitHub branches without changing the source checkout."""

from __future__ import annotations

import argparse
import concurrent.futures
import datetime as dt
import json
import sys
import tempfile
from collections import Counter, defaultdict
from pathlib import Path
from urllib.parse import quote

from devinfra.x.branch_inventory.cleanup import GitHubRemote, LocalBranches, apply_candidates, preview, validate_plan
from devinfra.x.branch_inventory.github import fetched_refs, pages, pr_history, run
from devinfra.x.branch_inventory.interactive import confirm_selection, edit_selection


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
    heads_ref: str = "refs/heads",
) -> dict:
    ref_lines = run(
        "git",
        "for-each-ref",
        "--format=%(refname)%09%(objectname)%09%(committerdate:iso-strict)",
        f"{heads_ref}/",
        cwd=repo,
    ).splitlines()
    refs = {
        name.removeprefix(f"{heads_ref}/"): (sha, date)
        for name, sha, date in (line.split("\t", 2) for line in ref_lines)
    }
    if default not in refs:
        raise ValueError(f"default branch {default!r} was absent from the Git snapshot")
    base = refs[default][0]
    merged = set(
        run("git", "for-each-ref", f"--merged={base}", "--format=%(refname)", f"{heads_ref}/", cwd=repo).splitlines()
    )
    merged = {name.removeprefix(f"{heads_ref}/") for name in merged}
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
        exact_prs = [pr for pr in history if pr["headRefOid"] == sha]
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
        elif any(pr["state"] == "MERGED" and pr["baseRefName"] == default for pr in exact_prs):
            category = "merged_pr_exact_tip"
        elif any(pr["state"] == "CLOSED" for pr in exact_prs):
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
                "pr_history": history,
                "same_tip_as": sorted(other for other in groups[sha] if other != name),
            }
        )
    return {
        "repository": slug,
        "default_branch": default,
        "default_sha": base,
        "generated_at": dt.datetime.now(dt.UTC).isoformat(),
        "patch_equivalence_checked": check_patches,
        "pr_history_checked": check_history,
        "counts": dict(sorted(Counter(row["category"] for row in rows).items())),
        "branches": rows,
    }


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--remote", default="origin", help="Git remote to inventory (default: origin)")
    parser.add_argument("--repo", help="GitHub owner/repo; defaults to gh's repository for this checkout")
    parser.add_argument(
        "--output", type=Path, help="JSON preview path (default: stdout); required for the apply ledger"
    )
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--apply", type=Path, help="delete only candidates from this previously reviewed preview")
    mode.add_argument("--interactive", action="store_true", help="review in Git's editor and confirm (default)")
    mode.add_argument("--preview", action="store_true", help="write a read-only JSON preview")
    parser.add_argument(
        "--patch-equivalence", action="store_true", help="also compare individual commits by patch ID (slower)"
    )
    parser.add_argument("--workers", type=int, default=4, help="parallel patch comparisons (default: 4)")
    parser.add_argument(
        "--batch-size", type=int, default=50, help="atomic GitHub deletions per batch (1-50; default: 50)"
    )
    args = parser.parse_args(argv)
    args.interactive = args.interactive or not (args.preview or args.apply or args.output)
    if args.workers < 1:
        parser.error("--workers must be positive")
    if not 1 <= args.batch_size <= 50:
        parser.error("--batch-size must be between 1 and 50")
    if args.apply and not args.output:
        parser.error("--apply requires --output for the results ledger")
    if args.apply and args.apply.resolve() == args.output.resolve():
        parser.error("--output must differ from the preview supplied to --apply")
    if args.interactive and args.output:
        parser.error("--interactive writes its results ledger automatically; omit --output")
    if args.interactive and not (sys.stdin.isatty() and sys.stdout.isatty()):
        parser.error("interactive review requires a terminal; use --preview for read-only JSON output")
    return args


def main() -> None:
    args = parse_args()
    remote_url = run("git", "remote", "get-url", args.remote).strip()
    slug = json.loads(run("gh", "repo", "view", remote_url, "--json", "nameWithOwner"))["nameWithOwner"]
    if args.repo and args.repo.casefold() != slug.casefold():
        raise SystemExit(f"--repo {args.repo!r} does not match remote repository {slug!r}")
    metadata = json.loads(run("gh", "api", f"repos/{slug}"))
    local = LocalBranches(Path.cwd(), metadata["default_branch"])
    plan = json.loads(args.apply.read_text()) if args.apply else None
    candidates = validate_plan(plan, slug, metadata["default_branch"]) if plan is not None else []
    common = Path(run("git", "rev-parse", "--path-format=absolute", "--git-common-dir").strip())
    if (common / "shallow").exists():
        raise ValueError("shallow repositories cannot establish branch ancestry reliably")
    scratch = Path(tempfile.gettempdir()) / "agents" / dt.date.today().strftime("%Y_%m_%d") / "branch-inventory"
    scratch.mkdir(parents=True, exist_ok=True)
    repo = Path.cwd()
    print("Fetching remote branch heads into temporary refs...", file=sys.stderr)
    with fetched_refs(repo, remote_url) as namespace:
        if plan is not None:
            ledger = apply_candidates(
                GitHubRemote(slug, remote_url, repo, namespace),
                metadata["default_branch"],
                candidates,
                args.output,
                local,
                batch_size=args.batch_size,
            )
            counts = Counter(result["status"] for result in ledger["results"])
            print(f"Cleanup results: {dict(counts)}; ledger: {args.output}", file=sys.stderr)
            if counts.get("error") or any(r.get("local_status") == "error" for r in ledger["results"]):
                raise SystemExit(1)
            return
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
            check_history=True,
            heads_ref=f"{namespace}/heads",
        )
        report["cleanup_candidates"] = preview(report)
        report["local_cleanup"] = "same_name_same_sha"
        local_refs = local.snapshot()
        for candidate in report["cleanup_candidates"]:
            candidate["local_status"] = local.status(candidate["branch"], candidate["sha"], local_refs)
        if args.interactive:
            selected = edit_selection(report["cleanup_candidates"], run("git", "var", "GIT_EDITOR").strip(), scratch)
            if selected is None or not confirm_selection(selected):
                print("Cleanup cancelled; no refs deleted.", file=sys.stderr)
                return
            candidates = validate_plan({**report, "cleanup_candidates": selected}, slug, metadata["default_branch"])
            with tempfile.NamedTemporaryFile(dir=scratch, prefix="cleanup-results-", suffix=".json", delete=False) as f:
                result_path = Path(f.name)
            print(f"Cleanup results ledger: {result_path}", file=sys.stderr)
            ledger = apply_candidates(
                GitHubRemote(slug, remote_url, repo, namespace),
                metadata["default_branch"],
                candidates,
                result_path,
                local,
                batch_size=args.batch_size,
            )
            counts = Counter(result["status"] for result in ledger["results"])
            print(f"Cleanup results: {dict(counts)}; ledger: {result_path}", file=sys.stderr)
            if counts.get("error") or any(r.get("local_status") == "error" for r in ledger["results"]):
                raise SystemExit(1)
            return
    rendered = json.dumps(report, indent=2) + "\n"
    if args.output:
        args.output.write_text(rendered)
    else:
        print(rendered, end="")
    print(f"{sum(report['counts'].values())} branches: {report['counts']}", file=sys.stderr)
    print(f"Preview: {len(report['cleanup_candidates'])} cleanup candidates; no refs deleted", file=sys.stderr)
    print(f"Inventory and cleanup preview written to {args.output or 'stdout'}", file=sys.stderr)


if __name__ == "__main__":
    main()
