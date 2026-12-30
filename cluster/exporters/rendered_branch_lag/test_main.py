from datetime import UTC, datetime

import httpx
import pytest_bazel
from fastapi.testclient import TestClient

from cluster.exporters.rendered_branch_lag.main import Settings, create_app
from cluster.rendered.trailer import SOURCE_TRAILER

_SETTINGS = Settings(
    repository="fake-owner/fake-repo",
    source_branch="fake-source",
    rendered_branch="fake-rendered",
    token="test-token",
    github_url="https://github.test",
)
_RENDERED_SOURCE = "a" * 40
_NOW = 1_800_000_000
_LABELS = 'repository="fake-owner/fake-repo",source_branch="fake-source",rendered_branch="fake-rendered"'


def _commit(message: str) -> dict[str, object]:
    return {"commit": {"message": message}}


def _render(source: str) -> dict[str, object]:
    return _commit(f"Render {source[:12]}: subject\n\n{SOURCE_TRAILER}: {source}\n")


def _github_time(timestamp: int) -> str:
    # The shape GitHub returns: UTC with a `Z` suffix.
    return datetime.fromtimestamp(timestamp, UTC).strftime("%Y-%m-%dT%H:%M:%SZ")


def _scrape(rendered: list[dict[str, object]], *, unrendered_ages: list[int]) -> httpx.Response:
    """Scrape with `rendered` as the rendered branch's newest commits and one unrendered source
    commit per age in seconds, oldest first."""

    def github(request: httpx.Request) -> httpx.Response:
        assert request.headers["Authorization"] == f"Bearer {_SETTINGS.token}"
        if request.url.path == "/repos/fake-owner/fake-repo/commits":
            assert request.url.params["sha"] == _SETTINGS.rendered_branch
            return httpx.Response(200, json=rendered)
        assert request.url.path == f"/repos/fake-owner/fake-repo/compare/{_RENDERED_SOURCE}...fake-source"
        assert request.url.params["per_page"] == "1"
        return httpx.Response(
            200,
            json={
                "ahead_by": len(unrendered_ages),
                "commits": [
                    {"commit": {"committer": {"date": _github_time(_NOW - age)}}} for age in unrendered_ages[:1]
                ],
            },
        )

    with TestClient(create_app(_SETTINGS, clock=lambda: float(_NOW), transport=httpx.MockTransport(github))) as client:
        response: httpx.Response = client.get("/metrics")
        return response


def test_caught_up_branch_has_no_lag() -> None:
    response = _scrape([_render(_RENDERED_SOURCE)], unrendered_ages=[])
    assert response.status_code == 200
    samples = response.text.splitlines()
    assert f"rendered_branch_lag_seconds{{{_LABELS}}} 0.0" in samples
    assert f"rendered_branch_unrendered_commits{{{_LABELS}}} 0" in samples


def test_lag_is_the_age_of_the_oldest_unrendered_commit() -> None:
    response = _scrape([_render(_RENDERED_SOURCE)], unrendered_ages=[900, 60])
    samples = response.text.splitlines()
    assert f"rendered_branch_lag_seconds{{{_LABELS}}} 900.0" in samples
    assert f"rendered_branch_unrendered_commits{{{_LABELS}}} 2" in samples


def test_image_automation_commits_above_the_render_are_skipped() -> None:
    rendered = [_commit("chore: update images\n\nfake-image:1 -> fake-image:2\n"), _render(_RENDERED_SOURCE)]
    assert _scrape(rendered, unrendered_ages=[]).status_code == 200


def test_branch_without_a_render_fails_the_scrape() -> None:
    assert _scrape([_commit("hand edit\n")], unrendered_ages=[]).status_code == 502


if __name__ == "__main__":
    pytest_bazel.main()
