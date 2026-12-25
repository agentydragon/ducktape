from __future__ import annotations

from typing import Any

import pytest
import pytest_bazel

from devinfra.ci.rerun_lost_runner import RUNNER_LOST_TITLE, RerunApi, rerun_if_runner_lost

HEAD = "a" * 40
LOST = {"title": RUNNER_LOST_TITLE}
TEST_FAILURE = {"title": "Test failure"}


def workflow_run(*, attempt: int = 1, event: str = "pull_request") -> dict[str, Any]:
    return {
        "id": 20,
        "run_attempt": attempt,
        "head_sha": HEAD,
        "head_branch": "feature",
        "head_repository": {"owner": {"login": "owner"}},
        "event": event,
    }


class FakeApi(RerunApi):
    def __init__(self, *, annotations: dict[int, list[dict[str, str]]], open_head: str = HEAD) -> None:
        super().__init__(repository="owner/repo", token="token")
        self.annotations = annotations
        self.open_head = open_head
        self.reruns: list[int] = []

    def get(self, path: str) -> Any:
        if path == "actions/runs/20/attempts/1/jobs?per_page=100":
            failed = [{"id": job_id, "conclusion": "failure"} for job_id in self.annotations]
            return {"jobs": [{"id": 1, "conclusion": "success"}, *failed]}
        if path.startswith("check-runs/"):
            return self.annotations[int(path.split("/")[1])]
        if path == "pulls?state=open&head=owner:feature":
            return [{"head": {"sha": self.open_head}}]
        raise AssertionError(f"unexpected GET {path}")

    def rerun_failed_jobs(self, run_id: int) -> None:
        self.reruns.append(run_id)


@pytest.mark.parametrize("event", ["pull_request", "push"])
def test_reruns_a_first_attempt_that_only_lost_its_runner(event: str) -> None:
    api = FakeApi(annotations={7: [TEST_FAILURE, LOST]})

    assert rerun_if_runner_lost(api, workflow_run(event=event))
    assert api.reruns == [20]


@pytest.mark.parametrize(
    ("annotations", "attempt", "open_head"),
    [
        pytest.param({7: [LOST], 8: [TEST_FAILURE]}, 1, HEAD, id="another job failed for another reason"),
        pytest.param({7: [TEST_FAILURE]}, 1, HEAD, id="ordinary failure"),
        pytest.param({}, 1, HEAD, id="no failed job"),
        pytest.param({7: [LOST]}, 2, HEAD, id="already a rerun"),
        pytest.param({7: [LOST]}, 1, "b" * 40, id="PR head moved on"),
    ],
)
def test_does_not_rerun(annotations: dict[int, list[dict[str, str]]], attempt: int, open_head: str) -> None:
    api = FakeApi(annotations=annotations, open_head=open_head)

    assert not rerun_if_runner_lost(api, workflow_run(attempt=attempt))
    assert api.reruns == []


if __name__ == "__main__":
    pytest_bazel.main()
