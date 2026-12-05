"""Preview and apply SHA-guarded cleanup of explicitly selected branch refs."""

from __future__ import annotations

import json
import re
import subprocess
import sys
from pathlib import Path
from typing import Any
from urllib.parse import quote

from devinfra.x.branch_inventory.github import pages, pr_history, run


# TODO(https://github.com/agentydragon/ducktape/issues/22093): Decide branch-cleanup ownership with workspace-gc.
def preview(report: dict) -> list[dict]:
    candidates = []
    for row in report["branches"]:
        if row["category"] in {"default", "protected", "open_pr"}:
            continue
        reasons = []
        if row["category"] == "ancestor_of_default":
            reasons.append("ancestor_of_default")
        closed = [
            {"number": pr["number"], "url": pr["url"]}
            for pr in row["pr_history"]
            if pr["state"] == "CLOSED" and pr["headRefOid"] == row["sha"]
        ]
        if closed:
            reasons.append("closed_pr_exact_tip")
        if reasons:
            candidates.append({"branch": row["branch"], "sha": row["sha"], "reasons": reasons, "closed_prs": closed})
    return candidates


def validate_plan(report: dict, slug: str, default: str) -> list[dict]:
    if report.get("repository", "").casefold() != slug.casefold() or report.get("default_branch") != default:
        raise ValueError("preview repository or default branch does not match the live repository")
    candidates = report.get("cleanup_candidates")
    if not isinstance(candidates, list):
        raise ValueError("file is not a cleanup preview")
    names = set()
    for candidate in candidates:
        name = candidate["branch"]
        sha = candidate["sha"]
        reasons = candidate["reasons"]
        if name in names or name == default or not re.fullmatch(r"[0-9a-f]{40}|[0-9a-f]{64}", sha):
            raise ValueError(f"invalid or duplicate preview ref: {name!r}")
        if not reasons or not set(reasons) <= {"ancestor_of_default", "closed_pr_exact_tip"}:
            raise ValueError(f"invalid cleanup reasons for {name!r}")
        subprocess.run(["git", "check-ref-format", f"refs/heads/{name}"], check=True, stdout=subprocess.DEVNULL)
        names.add(name)
    return candidates


class GitHubRemote:
    def __init__(self, slug: str, remote_url: str, repo: Path, namespace: str):
        self.slug = slug
        self.remote_url = remote_url
        self.repo = repo
        self.namespace = namespace

    def default_branch(self) -> str:
        return str(json.loads(run("gh", "api", f"repos/{self.slug}"))["default_branch"])

    def protected_or_moved(self, name: str, sha: str) -> str | None:
        branch = json.loads(run("gh", "api", f"repos/{self.slug}/branches/{quote(name, safe='')}"))
        if branch["protected"]:
            return "protected"
        if branch["commit"]["sha"] != sha:
            return "moved"
        return None

    def has_open_pr(self, name: str) -> bool:
        owner = self.slug.split("/", 1)[0]
        query = quote(f"{owner}:{name}", safe="")
        prs = pages(f"repos/{self.slug}/pulls?state=open&head={query}&per_page=100")
        return any(
            pr["head"].get("repo")
            and pr["head"]["repo"]["full_name"].casefold() == self.slug.casefold()
            and pr["head"]["ref"] == name
            for pr in prs
        )

    def is_ancestor(self, default: str, sha: str) -> bool:
        run(
            "git",
            "fetch",
            "--quiet",
            "--atomic",
            "--no-auto-maintenance",
            "--no-tags",
            "--no-write-fetch-head",
            self.remote_url,
            f"+refs/heads/{default}:{self.namespace}/recheck/default",
            cwd=self.repo,
        )
        result = subprocess.run(
            ["git", "merge-base", "--is-ancestor", sha, f"{self.namespace}/recheck/default"], cwd=self.repo, check=False
        )
        if result.returncode not in (0, 1):
            raise subprocess.CalledProcessError(result.returncode, result.args)
        return result.returncode == 0

    def has_closed_pr(self, name: str, sha: str) -> bool:
        return any(pr["state"] == "CLOSED" and pr["headRefOid"] == sha for pr in pr_history(self.slug, [name])[name])

    def live_sha(self, name: str) -> str | None:
        ref = f"refs/heads/{name}"
        lines = run("git", "ls-remote", "--refs", "--heads", self.remote_url, ref, cwd=self.repo).splitlines()
        return next((line.split("\t", 1)[0] for line in lines if line.split("\t", 1)[1] == ref), None)

    def delete(self, name: str, sha: str) -> None:
        ref = f"refs/heads/{name}"
        run("git", "push", f"--force-with-lease={ref}:{sha}", self.remote_url, f":{ref}", cwd=self.repo)


def apply_candidates(remote: Any, default: str, candidates: list[dict], output: Path) -> dict:
    ledger = {
        "repository": remote.slug,
        "default_branch": default,
        "candidate_count": len(candidates),
        "candidates": candidates,
        "results": [],
    }

    def save() -> None:
        output.write_text(json.dumps(ledger, indent=2) + "\n")

    save()
    for candidate in candidates:
        name, sha = candidate["branch"], candidate["sha"]
        result = {"branch": name, "sha": sha, "status": "checking"}
        ledger["results"].append(result)
        save()
        try:
            initial_sha = remote.live_sha(name)
            if initial_sha != sha:
                result["status"] = "missing" if initial_sha is None else "moved"
            elif remote.default_branch() != default:
                result["status"] = "default_changed"
            elif not (
                ("ancestor_of_default" in candidate["reasons"] and remote.is_ancestor(default, sha))
                or ("closed_pr_exact_tip" in candidate["reasons"] and remote.has_closed_pr(name, sha))
            ):
                result["status"] = "reason_changed"
            elif remote.default_branch() != default:
                result["status"] = "default_changed"
            elif status := remote.protected_or_moved(name, sha):
                result["status"] = status
            elif remote.has_open_pr(name):
                result["status"] = "open_pr"
            elif (live_sha := remote.live_sha(name)) != sha:
                result["status"] = "missing" if live_sha is None else "moved"
            else:
                remote.delete(name, sha)
                result["status"] = "deleted" if remote.live_sha(name) is None else "deleted_ref_recreated"
        except (subprocess.CalledProcessError, ValueError, KeyError) as exc:
            result["status"] = "error"
            result["error"] = str(exc)
        save()
        print(f"{name}: {result['status']}", file=sys.stderr)
        if result["status"] == "error":
            break
    return ledger
