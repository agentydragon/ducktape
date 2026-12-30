"""Prometheus exporter for how far the rendered branch is behind the branch it is rendered from.

The lag is the age of the oldest source-branch commit that no rendered commit records yet
(`cluster/rendered/README.md`). It is 0 while the rendered branch is caught up, and it grows
whatever the reason no render arrived: a failed or hung workflow, a publisher that stopped
on a hand edit, or GitHub Actions not running at all.
"""

from __future__ import annotations

import logging
import os
import re
import time
from collections.abc import AsyncIterator, Callable
from contextlib import asynccontextmanager
from dataclasses import dataclass
from datetime import datetime
from pathlib import Path

import httpx
import uvicorn
from fastapi import FastAPI, HTTPException, Response

from cluster.rendered.trailer import SOURCE_TRAILER

logger = logging.getLogger(__name__)

_REPOSITORY_RE = re.compile(r"[A-Za-z0-9-]+/[A-Za-z0-9._-]+")
_BRANCH_RE = re.compile(r"[A-Za-z0-9._/-]+")
_TRAILER_RE = re.compile(rf"^{re.escape(SOURCE_TRAILER)}: ([0-9a-f]{{40}})$", re.MULTILINE)
# Image automation commits pins on top of a render, and those commits carry no trailer. One
# page is far more of them than land between two renders.
_RENDERED_COMMITS_PAGE = 100


class NoRenderFoundError(Exception):
    """No recent commit on the rendered branch records a source commit."""


@dataclass(frozen=True)
class Settings:
    repository: str
    source_branch: str
    rendered_branch: str
    token: str
    github_url: str = "https://api.github.com"

    @classmethod
    def from_env(cls) -> Settings:
        repository = os.environ["GITHUB_REPOSITORY"]
        if _REPOSITORY_RE.fullmatch(repository) is None:
            raise ValueError(f"invalid GitHub repository: {repository!r}")
        branches = {name: os.environ[name] for name in ("SOURCE_BRANCH", "RENDERED_BRANCH")}
        for name, branch in branches.items():
            if _BRANCH_RE.fullmatch(branch) is None:
                raise ValueError(f"invalid {name}: {branch!r}")
        token = Path(os.environ["GITHUB_TOKEN_FILE"]).read_text().strip()
        if not token:
            raise ValueError("GitHub token file is empty")
        return cls(
            repository=repository,
            source_branch=branches["SOURCE_BRANCH"],
            rendered_branch=branches["RENDERED_BRANCH"],
            token=token,
        )


@dataclass(frozen=True)
class Lag:
    unrendered_commits: int
    # Commit time of the oldest unrendered commit; None when there is none.
    oldest_unrendered_at: datetime | None

    def seconds(self, now: float) -> float:
        if self.oldest_unrendered_at is None:
            return 0.0
        return max(0.0, now - self.oldest_unrendered_at.timestamp())


async def _get(client: httpx.AsyncClient, settings: Settings, path: str, **params: str | int) -> httpx.Response:
    response = await client.get(
        f"{settings.github_url}/repos/{settings.repository}/{path}",
        params=params,
        headers={
            "Accept": "application/vnd.github+json",
            "Authorization": f"Bearer {settings.token}",
            "User-Agent": "ducktape-rendered-branch-lag-exporter",
            "X-GitHub-Api-Version": "2022-11-28",
        },
    )
    response.raise_for_status()
    return response


async def query_lag(client: httpx.AsyncClient, settings: Settings) -> Lag:
    rendered = await _get(
        client, settings, "commits", sha=settings.rendered_branch, per_page=_RENDERED_COMMITS_PAGE
    )
    sources = (_TRAILER_RE.search(commit["commit"]["message"]) for commit in rendered.json())
    source = next((match.group(1) for match in sources if match is not None), None)
    if source is None:
        raise NoRenderFoundError(
            f"none of the newest {_RENDERED_COMMITS_PAGE} commits on {settings.rendered_branch} "
            f"has a {SOURCE_TRAILER} trailer"
        )
    # The comparison lists commits oldest first, so one commit per page is the oldest unrendered one.
    comparison = (
        await _get(client, settings, f"compare/{source}...{settings.source_branch}", per_page=1, page=1)
    ).json()
    commits = comparison["commits"]
    return Lag(
        unrendered_commits=comparison["ahead_by"],
        oldest_unrendered_at=(
            datetime.fromisoformat(commits[0]["commit"]["committer"]["date"]) if commits else None
        ),
    )


def render_metrics(settings: Settings, lag: Lag, now: float) -> str:
    labels = (
        f'repository="{settings.repository}",source_branch="{settings.source_branch}",'
        f'rendered_branch="{settings.rendered_branch}"'
    )
    values = (
        (
            "rendered_branch_lag_seconds",
            "Age of the oldest source-branch commit the rendered branch has no render of; 0 when caught up.",
            lag.seconds(now),
        ),
        (
            "rendered_branch_unrendered_commits",
            "Source-branch commits newer than the last rendered one.",
            lag.unrendered_commits,
        ),
    )
    lines: list[str] = []
    for name, help_text, value in values:
        lines.extend((f"# HELP {name} {help_text}", f"# TYPE {name} gauge", f"{name}{{{labels}}} {value}"))
    return "\n".join((*lines, "# EOF", ""))


def create_app(
    settings: Settings, *, clock: Callable[[], float], transport: httpx.AsyncBaseTransport | None = None
) -> FastAPI:
    @asynccontextmanager
    async def lifespan(app: FastAPI) -> AsyncIterator[None]:
        async with httpx.AsyncClient(transport=transport, timeout=10) as client:
            app.state.github_client = client
            yield

    app = FastAPI(lifespan=lifespan)

    @app.get("/healthz")
    async def healthz() -> dict[str, str]:
        return {"status": "ok"}

    @app.get("/metrics")
    async def metrics() -> Response:
        try:
            lag = await query_lag(app.state.github_client, settings)
        except (httpx.HTTPError, NoRenderFoundError) as exc:
            logger.exception("rendered branch lag probe failed")
            raise HTTPException(status_code=502, detail=str(exc)) from exc
        return Response(
            render_metrics(settings, lag, clock()), media_type="application/openmetrics-text; version=1.0.0"
        )

    return app


def main() -> None:
    logging.basicConfig(level=logging.INFO)
    uvicorn.run(create_app(Settings.from_env(), clock=time.time), host="0.0.0.0", port=9173)


if __name__ == "__main__":
    main()
