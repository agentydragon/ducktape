"""The pull-request model shared by the worktree and branch classifiers.

Network-free: `workspace_gc` fetches PR state from GitHub and injects known or unavailable
branch statuses, so the classifiers stay offline-testable.
"""

from __future__ import annotations

import enum
from dataclasses import dataclass


class PrState(enum.StrEnum):
    """GitHub's `PullRequestState`, spelled as the GraphQL API returns it."""

    MERGED = "MERGED"
    OPEN = "OPEN"
    CLOSED = "CLOSED"


@dataclass(frozen=True, slots=True)
class PrInfo:
    number: int
    state: PrState
    head_sha: str | None = None  # tip the PR merged; lets branch_gc prune squash-merges
    base_ref: str | None = None  # branch the PR targeted; only the default branch proves landing


@dataclass(frozen=True, slots=True)
class PrLookupUnavailable:
    """GitHub PR state for this branch could not be confirmed during this scan."""

    detail: str


type PrLookupResult = PrInfo | PrLookupUnavailable
type PrStates = dict[str, PrLookupResult]


def pr_phrase(pr: PrInfo) -> str:
    match pr.state:
        case PrState.OPEN:
            return f"open PR #{pr.number}"
        case PrState.MERGED:
            return f"PR #{pr.number} merged"
        case PrState.CLOSED:
            return f"closed PR #{pr.number}"
