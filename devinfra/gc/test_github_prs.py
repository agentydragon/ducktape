import asyncio
import json
import pathlib
import re
import subprocess
from collections.abc import Callable

import httpx
import pytest
import pytest_bazel
import respx

from devinfra.gc import github_prs
from devinfra.gc.pull_request import PrInfo, PrLookupUnavailable, PrState

_GRAPHQL_URL = "https://api.github.com/graphql"
_ALIAS_RE = re.compile(r"\b(open\d+|landed\d+): pullRequests\(")


@pytest.fixture
def github_repo(tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch) -> pathlib.Path:
    """A repo whose origin is a GitHub remote, with a token in the environment.

    `pr_states` reads both through its own helpers, so nothing about credential or slug
    discovery is stubbed — only the HTTP boundary below is.
    """
    repo = tmp_path / "repo"
    repo.mkdir()
    subprocess.run(["git", "-C", str(repo), "init", "-q"], check=True)
    subprocess.run(["git", "-C", str(repo), "remote", "add", "origin", "https://github.com/owner/name"], check=True)
    monkeypatch.setenv("GITHUB_TOKEN", "test-token")
    return repo


def _merged_nodes_for(request: httpx.Request) -> dict:
    """Answer every alias with no open PR and one merged PR from this repository."""
    aliases = _ALIAS_RE.findall(json.loads(request.content)["query"])
    nodes = {
        alias: (
            {"nodes": [], "pageInfo": {"hasNextPage": False}}
            if alias.startswith("open")
            else {
                "nodes": [
                    {
                        "number": 1,
                        "state": "MERGED",
                        "headRefOid": "deadbeef",
                        "baseRefName": "main",
                        "headRepository": {"nameWithOwner": "owner/name"},
                    }
                ],
                "pageInfo": {"hasNextPage": False},
            }
        )
        for alias in aliases
    }
    return {"data": {"repository": nodes}}


def _always_merged(request: httpx.Request) -> httpx.Response:
    """Every batch resolves — the quota never runs out."""
    return httpx.Response(200, json=_merged_nodes_for(request))


def _refuse_batch_containing(branch: str, refusal: dict) -> Callable[[httpx.Request], httpx.Response]:
    """Refuse the one batch that asks about `branch`; every other batch resolves."""

    def handler(request: httpx.Request) -> httpx.Response:
        if json.dumps(branch) in json.loads(request.content)["query"]:
            return httpx.Response(200, json=refusal)
        return _always_merged(request)

    return handler


async def test_github_token_prefers_the_environment(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("GITHUB_TOKEN", "env-token")
    monkeypatch.setenv("PATH", "")  # `gh` must not even be looked up

    assert await github_prs._github_token() == "env-token"


async def test_github_token_falls_back_to_gh_auth_token(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    gh = tmp_path / "gh"
    gh.write_text('#!/bin/sh\n[ "$*" = "auth token" ] && echo gh-token\n')
    gh.chmod(0o755)
    monkeypatch.delenv("GITHUB_TOKEN", raising=False)
    monkeypatch.setenv("PATH", str(tmp_path))

    assert await github_prs._github_token() == "gh-token"


async def test_github_token_is_none_when_gh_is_missing_or_fails(
    tmp_path: pathlib.Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.delenv("GITHUB_TOKEN", raising=False)
    monkeypatch.setenv("PATH", str(tmp_path))  # no `gh` here
    assert await github_prs._github_token() is None

    gh = tmp_path / "gh"
    gh.write_text("#!/bin/sh\nexit 1\n")
    gh.chmod(0o755)
    assert await github_prs._github_token() is None


_RATE_LIMITED = {"data": None, "errors": [{"type": "RATE_LIMIT", "message": "exceeded"}]}
_NOT_FOUND = {"data": None, "errors": [{"type": "NOT_FOUND"}]}

# More branches than one request carries, so the sweep really does batch and the second
# batch is a separate round trip that can fail on its own. Sorted, the first batch is
# branch-000..049 and the second branch-050..059.
_BRANCHES = {f"branch-{i:03d}" for i in range(github_prs._GRAPHQL_BATCH + 10)}
_FIRST_BATCH = {branch for branch in _BRANCHES if branch < "branch-050"}
_SECOND_BATCH = _BRANCHES - _FIRST_BATCH


@respx.mock
async def test_pr_states_keeps_batches_that_resolved_when_another_hits_a_rate_limit(github_repo: pathlib.Path) -> None:
    """Quota exhaustion only makes that batch unknown; completed sibling batches stay useful."""
    respx.post(_GRAPHQL_URL).mock(side_effect=_refuse_batch_containing("branch-055", _RATE_LIMITED))
    results = await github_prs.pr_states(github_repo, _BRANCHES)
    assert results.keys() == _BRANCHES
    assert all(isinstance(results[branch], PrInfo) for branch in _FIRST_BATCH)
    assert all(isinstance(results[branch], PrLookupUnavailable) for branch in _SECOND_BATCH)

    respx.post(_GRAPHQL_URL).mock(side_effect=_refuse_batch_containing("branch-000", _RATE_LIMITED))
    results = await github_prs.pr_states(github_repo, _BRANCHES)
    assert all(isinstance(results[branch], PrInfo) for branch in _SECOND_BATCH)
    assert all(isinstance(results[branch], PrLookupUnavailable) for branch in _FIRST_BATCH)


@respx.mock
async def test_pr_states_still_reports_other_graphql_errors(github_repo: pathlib.Path) -> None:
    """Other GraphQL errors only make their own batch unknown."""
    respx.post(_GRAPHQL_URL).mock(side_effect=_refuse_batch_containing("branch-055", _NOT_FOUND))

    results = await github_prs.pr_states(github_repo, _BRANCHES)
    assert results.keys() == _BRANCHES
    assert all(isinstance(results[branch], PrInfo) for branch in _FIRST_BATCH)
    assert all(isinstance(results[branch], PrLookupUnavailable) for branch in _SECOND_BATCH)


async def test_missing_github_credentials_leave_pr_state_unknown(
    github_repo: pathlib.Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.delenv("GITHUB_TOKEN")
    monkeypatch.setenv("PATH", "")

    results = await github_prs.pr_states(github_repo, {"feature"})

    assert isinstance(results["feature"], PrLookupUnavailable)


async def test_non_github_remote_keeps_local_only_behavior(github_repo: pathlib.Path) -> None:
    process = await asyncio.create_subprocess_exec(
        "git",
        "-C",
        str(github_repo),
        "remote",
        "set-url",
        "origin",
        "git@forgejo.example:owner/name.git",
        stdout=asyncio.subprocess.DEVNULL,
        stderr=asyncio.subprocess.PIPE,
    )
    _, stderr = await process.communicate()
    assert process.returncode == 0, stderr.decode()

    assert await github_prs.pr_states(github_repo, {"feature"}) == {}


@respx.mock
async def test_open_query_finds_open_pr_even_when_recent_results_are_non_open(github_repo: pathlib.Path) -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        query = json.loads(request.content)["query"]
        assert 'open0: pullRequests(headRefName: "feature", states: [OPEN], first: 1)' in query
        assert 'landed0: pullRequests(headRefName: "feature", states: [MERGED, CLOSED], first: 10' in query
        connections = {}
        for alias in _ALIAS_RE.findall(query):
            if alias == "open0":
                connections[alias] = {
                    "nodes": [
                        {
                            "number": 42,
                            "state": "OPEN",
                            "headRefOid": "open-head",
                            "headRepository": {"nameWithOwner": "owner/name"},
                        }
                    ],
                    "pageInfo": {"hasNextPage": True},
                }
            else:
                connections[alias] = {
                    "nodes": [
                        {
                            "number": number,
                            "state": "MERGED" if number % 2 else "CLOSED",
                            "headRefOid": f"old-head-{number}",
                            "headRepository": {"nameWithOwner": "owner/name"},
                        }
                        for number in range(100, 90, -1)
                    ],
                    "pageInfo": {"hasNextPage": True},
                }
        return httpx.Response(200, json={"data": {"repository": connections}})

    respx.post(_GRAPHQL_URL).mock(side_effect=handler)

    assert await github_prs.pr_states(github_repo, {"feature"}) == {"feature": PrInfo(42, PrState.OPEN, "open-head")}


@respx.mock
async def test_open_fork_result_with_more_pages_is_unknown(github_repo: pathlib.Path) -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        connections = {}
        for alias in _ALIAS_RE.findall(json.loads(request.content)["query"]):
            if alias == "open0":
                connections[alias] = {
                    "nodes": [
                        {
                            "number": 12,
                            "state": "OPEN",
                            "headRefOid": "fork-head",
                            "headRepository": {"nameWithOwner": "contributor/name"},
                        }
                    ],
                    "pageInfo": {"hasNextPage": True},
                }
            else:
                connections[alias] = {"nodes": [], "pageInfo": {"hasNextPage": False}}
        return httpx.Response(200, json={"data": {"repository": connections}})

    respx.post(_GRAPHQL_URL).mock(side_effect=handler)

    result = await github_prs.pr_states(github_repo, {"feature"})

    assert isinstance(result["feature"], PrLookupUnavailable)
    assert "ambiguous" in result["feature"].detail


@respx.mock
async def test_landed_result_with_more_pages_is_unknown_even_if_a_merged_pr_was_found(
    github_repo: pathlib.Path,
) -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        connections = {}
        for alias in _ALIAS_RE.findall(json.loads(request.content)["query"]):
            connections[alias] = (
                {"nodes": [], "pageInfo": {"hasNextPage": False}}
                if alias.startswith("open")
                else {
                    "nodes": [
                        {
                            "number": 8,
                            "state": "MERGED",
                            "headRefOid": "possibly-stale-merged-head",
                            "baseRefName": "main",
                            "headRepository": {"nameWithOwner": "owner/name"},
                        }
                    ],
                    "pageInfo": {"hasNextPage": True},
                }
            )
        return httpx.Response(200, json={"data": {"repository": connections}})

    respx.post(_GRAPHQL_URL).mock(side_effect=handler)

    result = await github_prs.pr_states(github_repo, {"feature"})

    assert isinstance(result["feature"], PrLookupUnavailable)
    assert "incomplete" in result["feature"].detail


@respx.mock
async def test_graphql_alias_error_preserves_successful_branch_result(github_repo: pathlib.Path) -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        connections = {
            "open0": {"nodes": [], "pageInfo": {"hasNextPage": False}},
            "landed0": {
                "nodes": [
                    {
                        "number": 7,
                        "state": "MERGED",
                        "headRefOid": "merged-head",
                        "headRepository": {"nameWithOwner": "owner/name"},
                    }
                ],
                "pageInfo": {"hasNextPage": False},
            },
            "open1": None,
            "landed1": {"nodes": [], "pageInfo": {"hasNextPage": False}},
        }
        return httpx.Response(
            200,
            json={
                "data": {"repository": connections},
                "errors": [{"message": "open query failed", "path": ["repository", "open1"]}],
            },
        )

    respx.post(_GRAPHQL_URL).mock(side_effect=handler)

    results = await github_prs.pr_states(github_repo, {"a-known", "z-unknown"})

    assert results["a-known"] == PrInfo(7, PrState.MERGED, "merged-head")
    assert isinstance(results["z-unknown"], PrLookupUnavailable)


@respx.mock
async def test_pr_states_resolves_every_branch_when_the_quota_holds(github_repo: pathlib.Path) -> None:
    """The happy path still sweeps every batch — the anchor for the two failure cases."""
    respx.post(_GRAPHQL_URL).mock(side_effect=_always_merged)

    results = await github_prs.pr_states(github_repo, _BRANCHES)
    assert results.keys() == _BRANCHES
    assert all(isinstance(result, PrInfo) and result.state is PrState.MERGED for result in results.values())


@respx.mock
async def test_pr_states_preserves_the_pr_target_branch(github_repo: pathlib.Path) -> None:
    respx.post(_GRAPHQL_URL).mock(side_effect=_always_merged)

    assert await github_prs.pr_states(github_repo, {"feature"}) == {
        "feature": PrInfo(1, PrState.MERGED, "deadbeef", "main")
    }


@respx.mock
async def test_pr_states_has_several_batches_in_flight_at_once(github_repo: pathlib.Path) -> None:
    both_in_flight = asyncio.Barrier(2)  # a serial sweep would never get a second request to the barrier

    async def handler(request: httpx.Request) -> httpx.Response:
        async with asyncio.timeout(5):
            await both_in_flight.wait()
        return _always_merged(request)

    respx.post(_GRAPHQL_URL).mock(side_effect=handler)

    assert (await github_prs.pr_states(github_repo, _BRANCHES)).keys() == _BRANCHES


@respx.mock
async def test_pr_states_never_exceeds_the_concurrency_bound(github_repo: pathlib.Path) -> None:
    in_flight = 0
    peak = 0

    async def handler(request: httpx.Request) -> httpx.Response:
        nonlocal in_flight, peak
        in_flight += 1
        peak = max(peak, in_flight)
        await asyncio.sleep(0)  # yield so other requests can start while this one is "open"
        in_flight -= 1
        return _always_merged(request)

    respx.post(_GRAPHQL_URL).mock(side_effect=handler)
    many = {f"branch-{i:04d}" for i in range(github_prs._GRAPHQL_BATCH * 12)}

    assert (await github_prs.pr_states(github_repo, many)).keys() == many
    assert peak <= github_prs._MAX_CONCURRENT_REQUESTS


if __name__ == "__main__":
    pytest_bazel.main()
