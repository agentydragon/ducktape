from __future__ import annotations

import json
import subprocess
import uuid
from collections.abc import Iterator
from contextlib import contextmanager
from pathlib import Path


def run(*args: str, cwd: Path | None = None) -> str:
    return subprocess.run(args, cwd=cwd, check=True, stdout=subprocess.PIPE, text=True).stdout


@contextmanager
def fetched_refs(repo: Path, remote_url: str) -> Iterator[str]:
    """Fetch into a per-run namespace and remove its refs on every normal exit."""
    namespace = f"refs/branch-inventory/{uuid.uuid4().hex}"
    try:
        run(
            "git",
            "fetch",
            "--quiet",
            "--atomic",
            "--no-auto-maintenance",
            "--no-tags",
            "--no-write-fetch-head",
            remote_url,
            f"+refs/heads/*:{namespace}/heads/*",
            cwd=repo,
        )
        yield namespace
    finally:
        refs = run("git", "for-each-ref", "--format=%(refname)%09%(objectname)", f"{namespace}/", cwd=repo)
        if refs:
            commands = "".join(
                f"delete {ref} {sha}\n" for ref, sha in (line.split("\t", 1) for line in refs.splitlines())
            )
            subprocess.run(["git", "update-ref", "--stdin"], input=commands, text=True, cwd=repo, check=True)


def pages(endpoint: str) -> list[dict]:
    return [item for page in json.loads(run("gh", "api", "--paginate", "--slurp", endpoint)) for item in page]


def pr_history(slug: str, names: list[str]) -> dict[str, list[dict]]:
    owner, repository = slug.split("/", 1)
    histories: dict[str, list[dict]] = {name: [] for name in names}
    pending: list[tuple[str, str | None]] = [(name, None) for name in names]
    while pending:
        batch, pending = pending[:50], pending[50:]
        fields = " ".join(
            f"b{i}: pullRequests(headRefName: {json.dumps(name)}, first: 20, after: {json.dumps(cursor)}, "
            "orderBy: {field: UPDATED_AT, direction: DESC}) "
            "{ pageInfo { hasNextPage endCursor } nodes { number state url baseRefName headRefOid "
            "headRepository { nameWithOwner } } }"
            for i, (name, cursor) in enumerate(batch)
        )
        query = f"query {{ repository(owner: {json.dumps(owner)}, name: {json.dumps(repository)}) {{ {fields} }} }}"
        result = json.loads(run("gh", "api", "graphql", "-f", f"query={query}"))
        if result.get("errors") or not result.get("data", {}).get("repository"):
            raise ValueError(f"GitHub PR history query failed: {result.get('errors')}")
        data = result["data"]["repository"]
        for i, (name, _) in enumerate(batch):
            connection = data[f"b{i}"]
            histories[name].extend(
                node
                for node in connection["nodes"]
                if node["headRepository"] and node["headRepository"]["nameWithOwner"].casefold() == slug.casefold()
            )
            if connection["pageInfo"]["hasNextPage"]:
                pending.append((name, connection["pageInfo"]["endCursor"]))
    return histories
