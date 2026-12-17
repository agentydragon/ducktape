"""Heads-up on open BuildBuddy incidents, for bbr to print before a run.

Advisory only: a slow or failed lookup never blocks a run (see `incident_notice`).
"""

import json
import os
import time
import urllib.request
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path

# BuildBuddy's status page (https://status.buildbuddy.io) is an Upptime site: every incident is an issue
# in this repository, labelled with the affected component's slug, open until resolved. The uptime
# monitor only pings app.buildbuddy.io, so these issues are where remote-execution trouble shows up.
_ISSUES_URL = (
    "https://api.github.com/repos/buildbuddy-io/buildbuddy-status/issues"
    "?state=open&labels=status,build-buddy-cloud&per_page=10"
)
_FETCH_TIMEOUT_SECONDS = 3
# Unauthenticated GitHub API calls are limited per IP, and agents run bbr in bursts.
_CACHE_TTL_SECONDS = 300


@dataclass(frozen=True)
class Incident:
    title: str
    url: str


def fetch_open_incidents() -> list[Incident]:
    request = urllib.request.Request(
        _ISSUES_URL, headers={"Accept": "application/vnd.github+json", "User-Agent": "bbr"}
    )
    with urllib.request.urlopen(request, timeout=_FETCH_TIMEOUT_SECONDS) as response:
        issues = json.load(response)
    # Untyped external payload: read only the two fields we show.
    return [Incident(title=issue["title"], url=issue["html_url"]) for issue in issues]


def _incident_cache_path() -> Path:
    return Path(os.environ.get("XDG_CACHE_HOME") or Path.home() / ".cache") / "bbr" / "buildbuddy_incidents.json"


def open_incidents(fetch: Callable[[], list[Incident]]) -> list[Incident]:
    """Open BuildBuddy incidents, from a short-lived local cache when fresh. Raises if the lookup fails."""
    cache = _incident_cache_path()
    if cache.exists() and time.time() - cache.stat().st_mtime < _CACHE_TTL_SECONDS:
        return [Incident(**entry) for entry in json.loads(cache.read_text())]
    incidents = fetch()
    cache.parent.mkdir(parents=True, exist_ok=True)
    cache.write_text(json.dumps([{"title": incident.title, "url": incident.url} for incident in incidents]))
    return incidents


def incident_notice(fetch: Callable[[], list[Incident]]) -> str | None:
    """A heads-up for stderr when BuildBuddy reports an open incident; advisory, never blocks the run.

    A failed lookup is itself reported, in one line, because the answer is then unknown rather than "no incident".
    """
    try:
        incidents = open_incidents(fetch)
    except (OSError, ValueError, KeyError, TypeError) as error:
        return f"could not check BuildBuddy's status for open incidents ({error!r}); set BBR_SKIP_INCIDENT_CHECK=1 to stop checking"
    if not incidents:
        return None
    listed = "; ".join(f"{incident.title} ({incident.url})" for incident in incidents)
    return (
        f"BuildBuddy reports an open incident: {listed}. Remote-execution errors (pubsub, Redis, "
        "'max number of clients', timeouts) may be BuildBuddy's, not your change."
    )
