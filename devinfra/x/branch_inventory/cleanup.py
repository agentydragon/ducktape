"""Preview and apply SHA-guarded cleanup of explicitly selected branch refs."""

from __future__ import annotations

import itertools
import json
import re
import subprocess
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from rich.console import Console
from rich.progress import BarColumn, Progress, TaskProgressColumn, TextColumn
from rich.table import Column

from devinfra.x.branch_inventory.github import pages, pr_history, run


@dataclass(frozen=True)
class BatchState:
    default: str
    heads: dict[str, str]
    protected: set[str]
    open_prs: set[str]
    closed_tips: set[tuple[str, str]]
    ancestors: set[str]


# TODO(https://github.com/agentydragon/ducktape/issues/22093): Decide branch-cleanup ownership with workspace-gc.


class LocalBranches:
    def __init__(self, repo: Path, default: str):
        self.repo = repo
        self.protected = {default, "main", "master", "devel", "trunk"}

    def snapshot(self, name: str | None = None) -> dict[str, tuple[str, bool, bool]]:
        pattern = f"refs/heads/{name}" if name else "refs/heads/"
        output = run(
            "git",
            "for-each-ref",
            "--format=%(refname:strip=2)%09%(objectname)%09%(if)%(worktreepath)%(then)1%(else)0%(end)%09%(if)%(symref)%(then)1%(else)0%(end)",
            pattern,
            cwd=self.repo,
        )
        return {
            branch: (sha, checked_out == "1", symbolic == "1")
            for branch, sha, checked_out, symbolic in (line.split("\t", 3) for line in output.splitlines())
        }

    def status(self, name: str, sha: str, refs: dict[str, tuple[str, bool, bool]]) -> str:
        if name in self.protected:
            return "protected"
        if name not in refs:
            return "missing"
        local_sha, checked_out, symbolic = refs[name]
        if symbolic:
            return "symbolic"
        if checked_out:
            return "checked_out"
        return "matching" if local_sha == sha else "moved"

    def delete_matching(self, name: str, sha: str) -> str:
        status = self.status(name, sha, self.snapshot(name))
        if status != "matching":
            return status
        result = subprocess.run(
            ["git", "update-ref", "--no-deref", "-d", f"refs/heads/{name}", sha],
            cwd=self.repo,
            check=False,
            capture_output=True,
            text=True,
        )
        if result.returncode:
            status = self.status(name, sha, self.snapshot(name))
            if status != "matching":
                return status
            raise subprocess.CalledProcessError(result.returncode, result.args, stderr=result.stderr)
        return "deleted"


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
    if report.get("local_cleanup") != "same_name_same_sha":
        raise ValueError("preview predates local cleanup; generate and review a new preview")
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
        if candidate.get("local_status") not in {
            "matching",
            "moved",
            "missing",
            "checked_out",
            "protected",
            "symbolic",
        }:
            raise ValueError(f"invalid local status for {name!r}")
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

    def fetch_default(self, default: str) -> None:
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

    def is_ancestor(self, sha: str) -> bool:
        result = subprocess.run(
            ["git", "merge-base", "--is-ancestor", sha, f"{self.namespace}/recheck/default"], cwd=self.repo, check=False
        )
        if result.returncode not in (0, 1):
            raise subprocess.CalledProcessError(result.returncode, result.args)
        return result.returncode == 0

    def live_heads(self) -> dict[str, str]:
        lines = run("git", "ls-remote", "--refs", "--heads", self.remote_url, cwd=self.repo).splitlines()
        return {ref.removeprefix("refs/heads/"): sha for sha, ref in (line.split("\t", 1) for line in lines)}

    def inspect_batch(self, default: str, candidates: list[dict]) -> BatchState:
        current_default = self.default_branch()
        if current_default != default:
            return BatchState(current_default, {}, set(), set(), set(), set())
        protected = {b["name"] for b in pages(f"repos/{self.slug}/branches?protected=true&per_page=100")}
        prs = pages(f"repos/{self.slug}/pulls?state=open&per_page=100")
        open_prs = {
            p["head"]["ref"]
            for p in prs
            if p["head"].get("repo") and p["head"]["repo"]["full_name"].casefold() == self.slug.casefold()
        }
        names = [c["branch"] for c in candidates if "closed_pr_exact_tip" in c["reasons"]]
        histories = pr_history(self.slug, names) if names else {}
        closed_tips = {
            (name, p["headRefOid"]) for name, history in histories.items() for p in history if p["state"] == "CLOSED"
        }
        ancestors = set()
        if any("ancestor_of_default" in c["reasons"] for c in candidates):
            self.fetch_default(default)
            ancestors = {
                c["sha"] for c in candidates if "ancestor_of_default" in c["reasons"] and self.is_ancestor(c["sha"])
            }
        heads = self.live_heads()
        return BatchState(self.default_branch(), heads, protected, open_prs, closed_tips, ancestors)

    def delete_batch(self, candidates: list[dict]) -> None:
        refs = [(f"refs/heads/{c['branch']}", c["sha"]) for c in candidates]
        leases = [f"--force-with-lease={ref}:{sha}" for ref, sha in refs]
        run(
            "git",
            "push",
            "--quiet",
            "--atomic",
            *leases,
            self.remote_url,
            *(f":{ref}" for ref, _ in refs),
            cwd=self.repo,
        )


def apply_candidates(
    remote: Any,
    default: str,
    candidates: list[dict],
    output: Path,
    local: LocalBranches | None = None,
    *,
    batch_size: int = 50,
) -> dict:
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
    console = Console(stderr=True)
    last_deleted = "none yet"
    with Progress(
        TextColumn("Cleaning branches"),
        BarColumn(bar_width=24),
        TaskProgressColumn(),
        TextColumn("{task.completed}/{task.total}"),
        TextColumn("last deleted: {task.fields[last]}", table_column=Column(no_wrap=True, overflow="ellipsis")),
        console=console,
        disable=not console.is_terminal,
    ) as progress:
        task = progress.add_task("cleanup", total=len(candidates), last=last_deleted)
        for batch in itertools.batched(candidates, batch_size, strict=False):
            results = [{"branch": c["branch"], "sha": c["sha"], "status": "checking"} for c in batch]
            ledger["results"].extend(results)
            save()
            try:
                state = remote.inspect_batch(default, list(batch))
                ready = []
                for candidate, result in zip(batch, results, strict=True):
                    name, sha = candidate["branch"], candidate["sha"]
                    if state.default != default:
                        result["status"] = "default_changed"
                    elif (live_sha := state.heads.get(name)) != sha:
                        result["status"] = "missing" if live_sha is None else "moved"
                    elif name in state.protected:
                        result["status"] = "protected"
                    elif name in state.open_prs:
                        result["status"] = "open_pr"
                    elif not (
                        ("ancestor_of_default" in candidate["reasons"] and sha in state.ancestors)
                        or ("closed_pr_exact_tip" in candidate["reasons"] and (name, sha) in state.closed_tips)
                    ):
                        result["status"] = "reason_changed"
                    else:
                        ready.append(candidate)
                save()
                if ready:
                    remote.delete_batch(ready)
                    remaining = remote.live_heads()
                    for result in results:
                        if result["status"] == "checking":
                            result["status"] = (
                                "deleted" if result["branch"] not in remaining else "deleted_ref_recreated"
                            )
            except (OSError, subprocess.CalledProcessError, ValueError, KeyError) as exc:
                message = (
                    f"command failed with exit code {exc.returncode}; see command output above"
                    if isinstance(exc, subprocess.CalledProcessError)
                    else str(exc)
                )
                console.print(f"Remote cleanup failed: {message}. Results: {output}")
                for result in results:
                    if result["status"] == "checking":
                        result["status"] = "error"
                        result["error"] = str(exc)
            save()
            for candidate, result in zip(batch, results, strict=True):
                if result["status"] == "deleted":
                    last_deleted = result["branch"]
                    if local is not None:
                        try:
                            result["local_status"] = (
                                local.delete_matching(candidate["branch"], candidate["sha"])
                                if candidate.get("local_status") == "matching"
                                else "not_selected"
                            )
                        except (OSError, subprocess.CalledProcessError, ValueError, KeyError) as exc:
                            result["local_status"] = "error"
                            result["local_error"] = str(exc)
                            console.print(f"Local cleanup failed for {candidate['branch']}: {exc}. Results: {output}")
                        save()
                progress.update(task, advance=1, last=last_deleted, refresh=console.is_terminal)
            if not console.is_terminal:
                console.print(f"Processed {len(ledger['results'])}/{len(candidates)}; last deleted: {last_deleted}")
            if any(result["status"] == "error" or result.get("local_status") == "error" for result in results):
                break
    return ledger
