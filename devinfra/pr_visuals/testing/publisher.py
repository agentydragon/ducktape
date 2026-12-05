from __future__ import annotations

import hashlib
import subprocess
from collections.abc import Callable
from dataclasses import dataclass, field
from pathlib import Path
from types import SimpleNamespace
from typing import TYPE_CHECKING, Any, NoReturn, cast
from unittest.mock import Mock

import pytest
from botocore.exceptions import ClientError
from PIL import Image

from devinfra.pr_visuals.artifacts import Runner
from devinfra.pr_visuals.bundle import target_slug
from devinfra.pr_visuals.collected import CollectedAsset, CollectedVariant, CollectedVisualTest
from devinfra.pr_visuals.metadata import ReviewAsset, ReviewIssue, ReviewResult, ReviewTest
from devinfra.pr_visuals.publisher import PublicationConfig, _parse_cli, publish_visual_review

if TYPE_CHECKING:
    from github import Github
    from types_boto3_s3.client import S3Client

HEAD_SHA = "0123456789abcdef0123456789abcdef01234567"
PR_HEAD_REF = "pr-owner:topic"
PR_CHECK_ID = "pr-visual-review:33060467222:1"
COMMENT_BASE_SHA = "f" * 40


def png(path: Path, color: tuple[int, int, int, int] = (10, 20, 30, 255), size: tuple[int, int] = (8, 8)) -> Path:
    Image.new("RGBA", size, color).save(path)
    return path


class FakeBaselineSource:
    def __init__(self, objects: dict[str, bytes]) -> None:
        self.objects = objects

    def fetch(self, key: str) -> bytes | None:
        return self.objects.get(key)


def publisher_argv(work_dir: Path, *options: str) -> list[str]:
    return [
        "publisher",
        "--ci-run-id",
        "33060467222",
        "--ci-run-attempt",
        "1",
        "--work-dir",
        str(work_dir),
        "--sha",
        HEAD_SHA,
        "--repository",
        "agentydragon/ducktape",
        "--endpoint",
        "https://s3.example",
        "--bucket",
        "pr-visuals",
        "--public-base-url",
        "https://s3.example/pr-visuals",
        *options,
    ]


def forbid(monkeypatch: pytest.MonkeyPatch, *names: str) -> None:
    """Fail the test if the application publisher reaches any of these."""

    def forbidden(name: str) -> Callable[..., NoReturn]:
        def fail(*_args: object, **_kwargs: object) -> NoReturn:
            pytest.fail(f"the publisher must not reach {name}")

        return fail

    for name in names:
        monkeypatch.setattr(f"devinfra.pr_visuals.publisher.{name}", forbidden(name))


class FakePublisherGithub:
    def __enter__(self) -> FakePublisherGithub:
        return self

    def __exit__(self, *_args: object) -> None:
        pass


def bazel_job(attempt: int, *, executed_in: int, conclusion: str) -> SimpleNamespace:
    return SimpleNamespace(
        name="bazel-ci / Test & Build",
        run_attempt=attempt,
        started_at=f"2026-01-01T{executed_in:02d}:00:00Z",
        completed_at=f"2026-01-01T{executed_in:02d}:05:00Z",
        conclusion=conclusion,
    )


@dataclass
class PublisherRun:
    config: PublicationConfig
    checks: list[dict[str, object]] = field(default_factory=list)
    comments: list[dict[str, object]] = field(default_factory=list)
    github: Mock = field(default_factory=Mock)
    superseded_by: int | None = None

    def publish(self, client: object, *, run: Runner | None = None) -> None:
        publish_visual_review(
            self.config,
            run=self.command_runner if run is None else run,
            client=cast("S3Client", client),
            github=cast("Github", self.github),
            workflow_url=None,
        )

    @staticmethod
    def command_runner(command: list[str | Path], **_kwargs: object) -> subprocess.CompletedProcess[str]:
        # The triggering run's test invocation is complete.
        words = [str(part) for part in command]
        if "status" in words:
            output = '{"invocation":[{"invocationStatus":"COMPLETE_INVOCATION_STATUS"}]}'
        elif "artifact" in words:
            output = "[]"
        else:
            raise AssertionError(f"unexpected command {words}")
        return subprocess.CompletedProcess(command, 0, output, "")


@pytest.fixture
def publisher_run(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> PublisherRun:
    """A PR publication with recorded GitHub writes."""
    config, _ = _parse_cli(
        publisher_argv(tmp_path / "work", "--pull-request-head", PR_HEAD_REF, "--check-external-id", PR_CHECK_ID)[1:]
    )
    run = PublisherRun(config)
    run.github.get_repo.return_value.get_workflow_run.return_value.jobs.return_value = [
        bazel_job(1, executed_in=1, conclusion="success")
    ]
    monkeypatch.setattr("devinfra.pr_visuals.publisher.upsert_check_run", lambda **kwargs: run.checks.append(kwargs))
    monkeypatch.setattr("devinfra.pr_visuals.publisher.superseding_attempt", lambda *_a, **_k: run.superseded_by)
    monkeypatch.setattr(
        "devinfra.pr_visuals.publisher.publish_pull_request_comment", lambda **kwargs: run.comments.append(kwargs)
    )

    monkeypatch.delenv("GITHUB_OUTPUT", raising=False)
    return run


class EmptyBucket:
    """An S3 bucket nothing was ever published to, remembering which keys it was asked for."""

    def __init__(self) -> None:
        self.requested: list[str] = []

    def get_object(self, **kwargs: str) -> NoReturn:
        self.requested.append(kwargs["Key"])
        raise ClientError({"Error": {"Code": "NoSuchKey"}}, "GetObject")


def asset_from_file(
    path: Path, *, case_id: str | None = None, checkpoint: str | None = None, label: str | None = None
) -> CollectedAsset:
    body = path.read_bytes()
    return CollectedAsset(
        case_id or f"publisher/test_publisher.py::{path.name}",
        checkpoint,
        "screenshot",
        label or path.stem,
        [
            CollectedVariant(
                path,
                hashlib.sha256(body).hexdigest(),
                [ReviewResult(invocation="test", configuration="config", run=1, shard=1, attempt=1, status="PASSED")],
            )
        ],
    )


def collected_test_from_files(
    label: str,
    title: str,
    paths: list[Path],
    *,
    repository: str = "r",
    configuration: str | None = "cfg",
    issues: list[ReviewIssue] | None = None,
) -> CollectedVisualTest:
    return CollectedVisualTest(
        label,
        target_slug(label, repository=repository),
        title,
        [asset_from_file(path) for path in paths],
        configuration,
        issues or [],
    )


def single_asset_test(directory: Path, label: str = "//ex:visuals", *, repository: str = "r") -> CollectedVisualTest:
    directory.mkdir(parents=True, exist_ok=True)
    image = png(directory / "screen.png", (10, 20, 30, 255))
    return collected_test_from_files(label, "Ex", [image], repository=repository)


def comment_asset(*, path: str, label: str, **kwargs: Any) -> ReviewAsset:
    return ReviewAsset(path=path, label=label, case_id=f"ui/test_visual.py::{path}", **kwargs)


def review_test(
    *assets: ReviewAsset,
    target_label: str = "//ex:visuals",
    slug: str = "ex-visuals-abcdef",
    title: str = "Ex",
    issues: list[ReviewIssue] | None = None,
    base_sha: str | None = None,
    merge_base_sha: str | None = COMMENT_BASE_SHA,
    baseline_fallback: bool | None = None,
) -> ReviewTest:
    return ReviewTest(
        target_label=target_label,
        slug=slug,
        title=title,
        assets=list(assets),
        issues=issues or [],
        base_sha=base_sha,
        merge_base_sha=merge_base_sha,
        baseline_fallback=baseline_fallback,
    )
