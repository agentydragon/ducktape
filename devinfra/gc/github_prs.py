"""GitHub pull-request state for local branches, fetched with batched GraphQL queries.

`workspace_gc` injects known and unavailable status results into the offline classifiers.
"""

from __future__ import annotations

import asyncio
import itertools
import json
import logging
import os
import re
import subprocess
from collections.abc import Iterable, Mapping, Sequence
from dataclasses import dataclass
from pathlib import Path
from typing import Any

import httpx

from devinfra.gc import git_repo
from devinfra.gc.pull_request import PrInfo, PrLookupResult, PrLookupUnavailable, PrState, PrStates

logger = logging.getLogger(__name__)

_PR_RANK = {PrState.MERGED: 2, PrState.CLOSED: 1}


async def _github_token() -> str | None:
    if token := os.environ.get("GITHUB_TOKEN"):
        return token
    try:
        process = await asyncio.create_subprocess_exec(
            "gh", "auth", "token", stdout=asyncio.subprocess.PIPE, stderr=asyncio.subprocess.DEVNULL
        )
    except OSError:
        return None
    try:
        stdout, _ = await process.communicate()
    except OSError, subprocess.SubprocessError:
        return None
    if process.returncode != 0:
        return None
    return stdout.decode().strip() or None


_REMOTE_SLUG_RE = re.compile(r"(?:github\.com[:/])([^/]+/[^/]+?)(?:\.git)?/?$")


def _repo_slug(repo: Path) -> str | None:
    """The `owner/name` GitHub slug of `repo`'s `origin` remote, for the GraphQL PR lookup.

    GitHub-specific and `origin`-specific on purpose — this only feeds the PR API call, unlike
    `git_repo.shares_a_remote`'s host-and-remote-agnostic match used to find foreign clones.
    """
    pg = git_repo.open_repo(repo)
    try:
        url = pg.remotes["origin"].url
    except KeyError:
        return None
    if url is None:
        return None
    match = _REMOTE_SLUG_RE.search(url)
    return match.group(1) if match else None


_GRAPHQL_URL = "https://api.github.com/graphql"
_GRAPHQL_BATCH = 50  # aliased pullRequests fields per request; well under GraphQL node limits
_MAX_CONCURRENT_REQUESTS = 4  # kept low: GitHub's secondary rate limits penalize bursts of concurrent requests


def _pr_query(owner: str, name: str, branches: list[str]) -> tuple[str, dict[str, tuple[str, bool]]]:
    """Fetch one filtered OPEN result and recent merged/closed PRs for every branch."""
    alias_to_branch: dict[str, tuple[str, bool]] = {}
    fields: list[str] = []
    for index, branch in enumerate(branches):
        open_alias = f"open{index}"
        landed_alias = f"landed{index}"
        alias_to_branch[open_alias] = (branch, True)
        alias_to_branch[landed_alias] = (branch, False)
        head_repo = "headRepository { nameWithOwner }"
        fields.extend(
            (
                f"{open_alias}: pullRequests(headRefName: {json.dumps(branch)}, states: [OPEN], first: 1) "
                f"{{ nodes {{ number state headRefOid baseRefName {head_repo} }} pageInfo {{ hasNextPage }} }}",
                f"{landed_alias}: pullRequests(headRefName: {json.dumps(branch)}, states: [MERGED, CLOSED], first: 10, "
                f"orderBy: {{field: UPDATED_AT, direction: DESC}}) "
                f"{{ nodes {{ number state headRefOid baseRefName {head_repo} }} pageInfo {{ hasNextPage }} }}",
            )
        )
    query = f"query {{ repository(owner: {json.dumps(owner)}, name: {json.dumps(name)}) {{ {' '.join(fields)} }} }}"
    return query, alias_to_branch


def _most_decisive(nodes: Iterable[PrInfo]) -> PrInfo | None:
    """Prefer a merged PR over a closed PR among same-repository results."""
    best: PrInfo | None = None
    for info in nodes:
        if best is None or _PR_RANK[info.state] > _PR_RANK[best.state]:
            best = info
    return best


def _same_repo_prs(nodes: Sequence[Mapping[str, Any]], slug: str) -> tuple[list[PrInfo], bool]:
    """Return matching PRs and whether every node identified its head repository."""
    matches: list[PrInfo] = []
    complete = True
    for node in nodes:
        if not isinstance(node, Mapping):
            complete = False
            continue
        head_repository = node.get("headRepository")
        head_slug = head_repository.get("nameWithOwner") if isinstance(head_repository, Mapping) else None
        if not isinstance(head_slug, str):
            complete = False
            continue
        if head_slug.casefold() != slug.casefold():
            continue
        try:
            matches.append(
                PrInfo(
                    number=node["number"],
                    state=PrState(node["state"]),
                    head_sha=node["headRefOid"],
                    base_ref=node.get("baseRefName"),
                )
            )
        except KeyError, TypeError, ValueError:
            complete = False
    return matches, complete


def _connection(connection: Any) -> tuple[Sequence[Mapping[str, Any]], bool | None] | None:
    """Read a GraphQL connection only when nodes and pagination are both explicit."""
    if not isinstance(connection, Mapping):
        return None
    nodes, page_info = connection.get("nodes"), connection.get("pageInfo")
    if not isinstance(nodes, list) or not isinstance(page_info, Mapping):
        return None
    has_next = page_info.get("hasNextPage")
    return nodes, has_next if isinstance(has_next, bool) else None


@dataclass(frozen=True, slots=True)
class _QuotaExhausted:
    """A batch GitHub refused with RATE_LIMIT."""

    branches: tuple[str, ...]


@dataclass(frozen=True, slots=True)
class _UnavailableBatch:
    branches: tuple[str, ...]
    detail: str


def _parse_batch_payload(
    owner: str, name: str, batch: Sequence[str], payload: Any, *, index: int, total: int
) -> dict[str, PrLookupResult] | _QuotaExhausted | _UnavailableBatch:
    _, alias_to_branch = _pr_query(owner, name, list(batch))
    if not isinstance(payload, Mapping):
        return _UnavailableBatch(tuple(batch), "GitHub GraphQL returned an invalid response")
    data = payload.get("data")
    if not isinstance(data, Mapping) or data.get("repository") is None:
        errors = payload.get("errors") or []
        if any(error.get("type") == "RATE_LIMIT" for error in errors):
            return _QuotaExhausted(tuple(batch))
        return _UnavailableBatch(tuple(batch), "GitHub GraphQL returned no repository data")
    repository = data["repository"]
    if not isinstance(repository, Mapping):
        return _UnavailableBatch(tuple(batch), "GitHub GraphQL returned invalid repository data")
    errored_aliases: set[str] = set()
    unscoped_error = False
    for error in payload.get("errors") or []:
        path = error.get("path") if isinstance(error, Mapping) else None
        if isinstance(path, list) and len(path) >= 2 and path[0] == "repository" and path[1] in alias_to_branch:
            errored_aliases.add(path[1])
        else:
            unscoped_error = True
    states: PrStates = {}
    for branch_index, branch in enumerate(batch):
        open_alias = f"open{branch_index}"
        landed_alias = f"landed{branch_index}"
        open_connection = _connection(repository.get(open_alias))
        if open_connection is None:
            states[branch] = PrLookupUnavailable("GitHub response omitted the OPEN query")
            continue
        open_nodes, open_has_next = open_connection
        open_matches, open_nodes_complete = _same_repo_prs(open_nodes, f"{owner}/{name}")
        if open_matches:
            open_pr = next((pr for pr in open_matches if pr.state is PrState.OPEN), None)
            if open_pr is None:
                states[branch] = PrLookupUnavailable("GitHub OPEN query returned a non-open result")
            else:
                states[branch] = open_pr
            continue
        if not open_nodes_complete or open_has_next is not False or open_alias in errored_aliases or unscoped_error:
            states[branch] = PrLookupUnavailable("GitHub OPEN results are incomplete or ambiguous")
            continue

        landed_connection = _connection(repository.get(landed_alias))
        if landed_connection is None:
            states[branch] = PrLookupUnavailable("GitHub response omitted merged/closed PR results")
            continue
        landed_nodes, landed_has_next = landed_connection
        landed_matches, landed_nodes_complete = _same_repo_prs(landed_nodes, f"{owner}/{name}")
        if (
            not landed_nodes_complete
            or landed_has_next is not False
            or landed_alias in errored_aliases
            or unscoped_error
        ):
            states[branch] = PrLookupUnavailable("GitHub merged/closed results are incomplete or ambiguous")
        elif (info := _most_decisive(landed_matches)) is not None:
            states[branch] = info
    logger.info("Finished GitHub PR state batch %d/%d", index, total)
    return states


async def _fetch_batch(
    client: httpx.AsyncClient,
    semaphore: asyncio.Semaphore,
    owner: str,
    name: str,
    batch: Sequence[str],
    *,
    index: int,
    total: int,
) -> dict[str, PrLookupResult] | _QuotaExhausted | _UnavailableBatch:
    async with semaphore:
        logger.info("Checking GitHub PR state batch %d/%d (%d branches)", index, total, len(batch))
        query, _ = _pr_query(owner, name, list(batch))
        try:
            payload = (await client.post(_GRAPHQL_URL, json={"query": query})).raise_for_status().json()
        except httpx.HTTPError, json.JSONDecodeError:
            return _UnavailableBatch(tuple(batch), "GitHub API request failed")
    try:
        return _parse_batch_payload(owner, name, batch, payload, index=index, total=total)
    except AttributeError, KeyError, TypeError, ValueError:
        return _UnavailableBatch(tuple(batch), "GitHub GraphQL returned an invalid response")


async def pr_states(repo: Path, branches: set[str]) -> PrStates:
    """Return known PR states and explicit unknowns for GitHub branches.

    Separate server-filtered OPEN and merged/closed `pullRequests(headRefName:)` fields fetch
    50 branches per request instead of a REST call per branch — a few round-trips rather than
    hundreds. Up to
    `_MAX_CONCURRENT_REQUESTS` batches are in flight at once. `headRefName` matches PR
    records, so a branch whose remote ref was deleted after merge still resolves. A confirmed
    branch with no PR is absent from the result; branches whose GitHub status could not be
    queried carry a `PrLookupUnavailable` entry. Non-GitHub repositories return an empty map,
    preserving local-only classification.
    """
    if not branches:
        return {}
    try:
        slug = _repo_slug(repo)
    except git_repo.INSPECTION_ERRORS:
        logger.warning("PR check unavailable: could not inspect the GitHub remote", exc_info=True)
        return {branch: PrLookupUnavailable("could not inspect the GitHub remote") for branch in branches}
    if slug is None:
        logger.warning("PR check skipped: origin is not a GitHub remote")
        return {}
    token = await _github_token()
    if token is None:
        logger.warning("PR check unavailable: no GITHUB_TOKEN and `gh auth token` unavailable")
        return {branch: PrLookupUnavailable("GitHub credentials unavailable") for branch in branches}
    owner, name = slug.split("/", 1)
    headers = {"Authorization": f"bearer {token}", "User-Agent": "workspace-gc"}
    batches = list(itertools.batched(sorted(branches), _GRAPHQL_BATCH, strict=False))
    logger.info("Checking GitHub PR state for %d branches in %d batches", len(branches), len(batches))
    semaphore = asyncio.Semaphore(_MAX_CONCURRENT_REQUESTS)
    async with httpx.AsyncClient(headers=headers, timeout=30) as client, asyncio.TaskGroup() as group:
        tasks = [
            group.create_task(_fetch_batch(client, semaphore, owner, name, batch, index=index, total=len(batches)))
            for index, batch in enumerate(batches, start=1)
        ]
    states: PrStates = {}
    exhausted = 0
    unavailable = 0
    for task in tasks:
        result = task.result()
        if isinstance(result, _QuotaExhausted):
            exhausted += 1
            states.update({branch: PrLookupUnavailable("GitHub GraphQL quota exhausted") for branch in result.branches})
        elif isinstance(result, _UnavailableBatch):
            unavailable += 1
            states.update({branch: PrLookupUnavailable(result.detail) for branch in result.branches})
        else:
            states.update(result)
    if exhausted:
        logger.warning(
            "PR check incomplete: GitHub GraphQL quota exhausted for %d of %d batches; "
            "%d of %d branches have unconfirmed PR state",
            exhausted,
            len(batches),
            sum(isinstance(state, PrLookupUnavailable) for state in states.values()),
            len(branches),
        )
    if unavailable:
        logger.warning("PR check incomplete: GitHub API lookup failed for %d of %d batches", unavailable, len(batches))
    if not exhausted and not unavailable:
        logger.info("GitHub PR state complete: %d/%d branches resolved", len(states), len(branches))
    return states
