"""Exercise the pin workflow's compare-and-set against mocked GitHub responses."""

import base64
import json
from types import SimpleNamespace

import httpx
import pytest
import pytest_bazel
import yaml
from python.runfiles import Runfiles

from devinfra.ci import sync_pins
from devinfra.ci.artifacts import REPO, Pin, Sources

PIN_PATH = "nix/artifact-pins.json"
TOKEN = "test-app-private-token"


def test_workflow_uses_python_push_mode() -> None:
    workspace = Runfiles.CreateOrRaise().root() / "ducktape"
    workflow = yaml.safe_load((workspace / ".github/workflows/sync-pins.yml").read_text())
    steps = workflow["jobs"]["sync"]["steps"]
    assert steps[0]["with"]["persist-credentials"] is False
    assert "uv run devinfra/ci/sync_pins.py --push" in steps[-1]["run"].splitlines()


@pytest.mark.parametrize("scenario", ["normal", "stale", "no-change", "no-change-race", "forbidden", "keeps-moving"])
def test_pin_sync_retries_only_stale_heads(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str], scenario: str
) -> None:
    monkeypatch.setenv("APP_TOKEN", TOKEN)
    monkeypatch.setenv("GH_TOKEN", "test-read-token")
    checked_pins: list[str] = []
    attempted_commits: list[str] = []
    head = "1" * 40

    def advance() -> None:
        nonlocal head
        head = f"{int(head[0]) + 1}" * 40

    def get_contents(path: str, *, ref: str) -> SimpleNamespace:
        assert path == PIN_PATH
        assert ref == head
        checked_pins.append(ref)
        return SimpleNamespace(
            decoded_content=Sources(pins={"unrelated": Pin(url=f"pin from {ref}", sha256="digest")}).model_dump_json()
        )

    repo = SimpleNamespace(
        get_branch=lambda branch: SimpleNamespace(commit=SimpleNamespace(sha=head)), get_contents=get_contents
    )
    monkeypatch.setattr(sync_pins, "Github", lambda **_: SimpleNamespace(get_repo=lambda _: repo))

    def plan(actual_repo, source: str, sources: Sources) -> sync_pins.PinUpdate | None:
        assert actual_repo is repo
        assert sources.pins["unrelated"].url == f"pin from {source}"
        if scenario == "no-change":
            return None
        if scenario == "no-change-race" and len(checked_pins) == 1:
            advance()
            return None
        sources.pins["workspace-gc-native"] = Pin(url=f"desired at {source}", sha256="digest")
        return sync_pins.PinUpdate(sources, ["workspace-gc-native"])

    monkeypatch.setattr(sync_pins, "plan_sync", plan)

    def commit(request: httpx.Request) -> httpx.Response:
        assert request.method == "POST"
        assert request.url == "https://api.github.com/graphql"
        assert request.headers["Authorization"] == f"Bearer {TOKEN}"
        payload = json.loads(request.content)
        assert "createCommitOnBranch" in payload["query"]
        inputs = payload["variables"]["input"]
        assert inputs["branch"] == {"repositoryNameWithOwner": REPO, "branchName": "devel"}
        assert inputs["expectedHeadOid"] == checked_pins[-1] == head
        assert inputs["message"] == {"headline": "chore: sync artifact pins (workspace-gc-native)"}
        (addition,) = inputs["fileChanges"]["additions"]
        assert addition["path"] == PIN_PATH
        contents = Sources.model_validate_json(base64.b64decode(addition["contents"], validate=True))
        assert contents.pins["unrelated"].url == f"pin from {head}"
        assert contents.pins["workspace-gc-native"].url == f"desired at {head}"
        attempted_commits.append(head)
        if scenario == "keeps-moving" or (scenario == "stale" and len(attempted_commits) == 1):
            advance()
            # Retry from the error type, independently of GitHub's wording.
            return httpx.Response(200, json={"errors": [{"type": "STALE_DATA", "message": "Branch moved"}]})
        if scenario == "forbidden":
            advance()
            return httpx.Response(
                200, json={"errors": [{"type": "FORBIDDEN", "message": f"Access denied for {TOKEN}"}]}
            )
        return httpx.Response(200, json={"data": {"createCommitOnBranch": {"commit": {"oid": "a" * 40}}}})

    client = httpx.Client
    monkeypatch.setattr(
        sync_pins.httpx, "Client", lambda **kwargs: client(transport=httpx.MockTransport(commit), **kwargs)
    )

    if scenario == "forbidden":
        with pytest.raises(SystemExit, match="GitHub rejected pin update: Access denied for") as exc:
            sync_pins.main(["--push"])
        assert TOKEN not in str(exc.value)
        assert attempted_commits == checked_pins == ["1" * 40]
    elif scenario == "keeps-moving":
        with pytest.raises(SystemExit, match="devel kept advancing during 4 pin-sync attempts"):
            sync_pins.main(["--push"])
        assert attempted_commits == checked_pins == [str(i) * 40 for i in range(1, 5)]
    else:
        sync_pins.main(["--push"])
        expected = {"normal": ["1"], "stale": ["1", "2"], "no-change": [], "no-change-race": ["2"]}[scenario]
        assert attempted_commits == [i * 40 for i in expected]
        assert (
            "No pin changes from" if scenario == "no-change" else "Updated: workspace-gc-native"
        ) in capsys.readouterr().out


if __name__ == "__main__":
    pytest_bazel.main()
