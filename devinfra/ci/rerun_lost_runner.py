"""Rerun a CI attempt once when BuildBuddy lost its remote runner.

Stdlib only: executed from the controller workflow's trusted default-branch SHA.

`bb remote` fails with `stream closed with task still claimed` when the BuildBuddy executor running the outer
runner drops its lease stream. Remote Bazel runs with server-side retries disabled, so the scheduler fails the
task instead of holding it for reconnection, and the runner's Bazel invocations end DISCONNECTED: no verdict
exists to wait for or reattach to (devinfra/buildbuddy/docs/remote.md § Lost remote runners). The bb-remote
action marks such a job with an annotation titled RUNNER_LOST_TITLE; this controller reruns the failed jobs
of a first attempt only when every failed job carries that mark. A rerun is a new attempt, so its Bazel
invocation IDs and visual review are fresh.
"""

from __future__ import annotations

import json
import os
from dataclasses import dataclass
from pathlib import Path
from typing import Any
from urllib.request import Request, urlopen

from devinfra.ci.pr_mergeability import GitHubApi

# Written by .github/actions/bb-remote/action.yml; keep in sync.
RUNNER_LOST_TITLE = "BuildBuddy remote runner lost"


class RerunApi(GitHubApi):
    def rerun_failed_jobs(self, run_id: int) -> None:
        # Exactly one request: a transport failure may follow an accepted write.
        request = Request(
            f"{self.api_url}/repos/{self.repository}/actions/runs/{run_id}/rerun-failed-jobs",
            method="POST",
            headers={
                "Accept": "application/vnd.github+json",
                "Authorization": f"Bearer {self.token}",
                "User-Agent": "ducktape-rerun-lost-runner",
                "X-GitHub-Api-Version": "2022-11-28",
            },
        )
        with urlopen(request, timeout=30) as response:
            if response.status != 201:
                raise RuntimeError(f"Unexpected rerun response: HTTP {response.status}")


@dataclass(frozen=True)
class Trigger:
    run_id: int
    attempt: int
    head_sha: str
    head_branch: str
    owner: str

    @classmethod
    def parse(cls, run: dict[str, Any]) -> Trigger:
        return cls(
            run_id=run["id"],
            attempt=run["run_attempt"],
            head_sha=run["head_sha"],
            head_branch=run["head_branch"],
            owner=run["head_repository"]["owner"]["login"],
        )


def runner_lost_jobs(api: GitHubApi, trigger: Trigger) -> bool:
    """Whether the attempt failed, and only because BuildBuddy lost a remote runner."""
    jobs = api.get(f"actions/runs/{trigger.run_id}/attempts/{trigger.attempt}/jobs?per_page=100")["jobs"]
    failed = [job for job in jobs if job["conclusion"] == "failure"]
    return bool(failed) and all(
        any(note["title"] == RUNNER_LOST_TITLE for note in api.get(f"check-runs/{job['id']}/annotations?per_page=100"))
        for job in failed
    )


def head_is_current(api: GitHubApi, trigger: Trigger, event: str) -> bool:
    if event == "push":
        return True
    pulls = api.get(f"pulls?state=open&head={trigger.owner}:{trigger.head_branch}")
    return any(pull["head"]["sha"] == trigger.head_sha for pull in pulls)


def rerun_if_runner_lost(api: RerunApi, run: dict[str, Any]) -> bool:
    trigger = Trigger.parse(run)
    if trigger.attempt != 1:
        print(f"Attempt {trigger.attempt} is already a rerun; not rerunning again.")
        return False
    if not runner_lost_jobs(api, trigger):
        print("No failed job is marked as a lost remote runner, or another failure is present.")
        return False
    if not head_is_current(api, trigger, run["event"]):
        print(f"{trigger.head_sha=} is no longer an open PR head; not rerunning.")
        return False
    api.rerun_failed_jobs(trigger.run_id)
    print(f"Reran failed jobs of run {trigger.run_id}: BuildBuddy lost its remote runner.")
    return True


def main() -> None:
    event = json.loads(Path(os.environ["GITHUB_EVENT_PATH"]).read_text())
    api = RerunApi(repository=os.environ["GITHUB_REPOSITORY"], token=os.environ["GITHUB_TOKEN"])
    rerun_if_runner_lost(api, event["workflow_run"])


if __name__ == "__main__":
    main()
