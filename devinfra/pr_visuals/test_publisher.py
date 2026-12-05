from __future__ import annotations

import json
import subprocess
from dataclasses import replace
from pathlib import Path
from typing import TYPE_CHECKING, NoReturn
from unittest.mock import Mock

import pytest
import pytest_bazel

from devinfra.buildbuddy.ci.invocation_ids import invocation_id
from devinfra.pr_visuals.collected import CollectedVisualTest
from devinfra.pr_visuals.comment_publishing import CommentUpdate
from devinfra.pr_visuals.github_comment import CommentState
from devinfra.pr_visuals.publisher import main as cli_main, wait_for_test_invocations
from devinfra.pr_visuals.pull_request import PullRequestRef

if TYPE_CHECKING:
    pass
from devinfra.pr_visuals.testing.publisher import (
    HEAD_SHA,
    PR_CHECK_ID,
    PR_HEAD_REF,
    EmptyBucket,
    FakePublisherGithub,
    PublisherRun,
    bazel_job,
    forbid,
    publisher_argv,
    single_asset_test,
)

pytest_plugins = ("devinfra.pr_visuals.testing.publisher",)


@pytest.mark.parametrize("pull_request_head", [None, "pr-owner:topic"])
@pytest.mark.parametrize(
    ("attempt", "producer", "bazel_conclusion"),
    [(1, 1, "failure"), (2, 2, "failure"), (2, 1, "success"), (3, 2, "success")],
)
def test_publisher_uses_triggering_run_for_artifacts_and_failures(
    monkeypatch: pytest.MonkeyPatch,
    publisher_run: PublisherRun,
    pull_request_head: str | None,
    attempt: int,
    producer: int,
    bazel_conclusion: str,
) -> None:
    jobs = publisher_run.github.get_repo.return_value.get_workflow_run.return_value.jobs
    jobs.return_value = [
        bazel_job(n, executed_in=min(n, producer), conclusion=bazel_conclusion if n >= producer else "success")
        for n in range(1, attempt + 1)
    ]
    test_id = str(invocation_id(run_id="33060467222", attempt=str(producer), role="test"))
    build_id = str(invocation_id(run_id="33060467222", attempt=str(producer), role="build"))
    commands: list[list[str]] = []
    downloaded: list[list[str]] = []

    def fake_run(command: list[str | Path], **_kwargs: object) -> subprocess.CompletedProcess[str]:
        words = [str(part) for part in command]
        commands.append(words)
        if words[1:4] == ["--timeout", "30s", "invocation"] and words[4:] == ["status", test_id, "--json"]:
            output = '{"invocation":[{"invocationStatus":"COMPLETE_INVOCATION_STATUS"}]}'
        elif words[1] == "target" and words[2] in (test_id, build_id):
            output = "{}"
        else:
            pytest.fail(f"unexpected BuildBuddy command: {words}")
        return subprocess.CompletedProcess(command, 0, output, "")

    def download(invocations: list[str], _destination: Path, **_kwargs: object) -> list[CollectedVisualTest]:
        downloaded.append(invocations)
        return []

    monkeypatch.setattr("devinfra.pr_visuals.publisher.collect_visual_tests", download)
    monkeypatch.setattr(
        "devinfra.pr_visuals.publisher.find_reviewable_pull_request", lambda **_kwargs: PullRequestRef(8733, "c" * 40)
    )
    publisher_run.config = replace(
        publisher_run.config,
        ci_run_attempt=str(attempt),
        ci_conclusion="failure",
        pull_request_head=pull_request_head,
        check_external_id=f"pr-visual-review:33060467222:{attempt}" if pull_request_head else None,
    )

    publisher_run.publish(EmptyBucket(), run=fake_run)

    assert downloaded == [[test_id]]
    jobs.assert_called_once_with(_filter="all")
    assert [words[2] for words in commands if words[1] == "target"] == (
        [test_id, build_id] if bazel_conclusion == "failure" else []
    )
    assert publisher_run.checks[-1]["external_id"] == publisher_run.config.check_external_id
    if pull_request_head:
        update = publisher_run.comments[0]["update"]
        assert isinstance(update, CommentUpdate)
        assert update.state.ci_conclusion == bazel_conclusion


def test_missing_bazel_job_fails_this_attempt_before_reading_artifacts(
    monkeypatch: pytest.MonkeyPatch, publisher_run: PublisherRun
) -> None:
    publisher_run.config = replace(publisher_run.config, ci_run_attempt="2", pull_request_head=None)
    forbid(monkeypatch, "wait_for_test_invocations", "collect_visual_tests")

    with pytest.raises(ValueError, match="attempt 2 has no bazel-ci"):
        publisher_run.publish(EmptyBucket())

    assert [check["conclusion"] for check in publisher_run.checks] == ["failure"]
    assert "Bazel CI concluded" not in str(publisher_run.checks[0]["summary"])


def test_late_invocation_artifacts_are_read_only_after_completion(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, publisher_run: PublisherRun
) -> None:
    candidate = single_asset_test(tmp_path / "candidate", repository="agentydragon/ducktape")
    states = iter(["PARTIAL_INVOCATION_STATUS", "COMPLETE_INVOCATION_STATUS"])
    complete = False
    listed_after_completion: list[bool] = []

    def fake_run(command: list[str | Path], **_kwargs: object) -> subprocess.CompletedProcess[str]:
        words = [str(part) for part in command]
        assert words[words.index("invocation") + 1] == "status"
        assert words[words.index("status") + 1] == str(invocation_id(run_id="33060467222", attempt="1", role="test"))
        nonlocal complete
        state = next(states)
        complete = state == "COMPLETE_INVOCATION_STATUS"
        return subprocess.CompletedProcess(command, 0, json.dumps({"invocation": [{"invocationStatus": state}]}), "")

    def collect(invocations: list[str], _destination: Path, **_kwargs: object) -> list[CollectedVisualTest]:
        assert invocations == [str(invocation_id(run_id="33060467222", attempt="1", role="test"))]
        listed_after_completion.append(complete)
        return [candidate] if complete else []

    monkeypatch.setattr("devinfra.pr_visuals.publisher.collect_visual_tests", collect)
    monkeypatch.setattr("devinfra.pr_visuals.publisher.INVOCATION_POLL_SECONDS", 0)
    monkeypatch.setattr("devinfra.pr_visuals.publisher.upload_bundle", lambda *_a, **_k: None)
    monkeypatch.setattr(
        "devinfra.pr_visuals.publisher.find_reviewable_pull_request", lambda **_k: PullRequestRef(8733, "c" * 40)
    )

    publisher_run.publish(EmptyBucket(), run=fake_run)

    assert listed_after_completion == [True]
    assert [check["conclusion"] for check in publisher_run.checks] == ["success", "success"]


def test_incomplete_invocation_cannot_advance_a_devel_baseline(
    monkeypatch: pytest.MonkeyPatch, publisher_run: PublisherRun
) -> None:
    publisher_run.config = replace(publisher_run.config, pull_request_head=None, check_external_id=None)
    monkeypatch.setattr("devinfra.pr_visuals.publisher.wait_for_test_invocations", lambda *_a, **_k: "incomplete")
    forbid(monkeypatch, "collect_visual_tests", "upload_bundle", "write_baseline_pointers")

    with pytest.raises(RuntimeError, match="did not complete"):
        publisher_run.publish(EmptyBucket())

    assert [check["conclusion"] for check in publisher_run.checks] == ["failure"]


@pytest.mark.parametrize("first", [None, "PARTIAL_INVOCATION_STATUS", "DISCONNECTED_INVOCATION_STATUS"])
def test_wait_for_invocations_uses_terminal_state(first: str | None) -> None:
    statuses = iter([first, "COMPLETE_INVOCATION_STATUS"])
    waits: list[float] = []
    assert (
        wait_for_test_invocations(
            ["known"],
            run=lambda command, **_kwargs: subprocess.CompletedProcess(
                command,
                0,
                json.dumps({"invocation": [{"invocationStatus": state}] if (state := next(statuses)) else []}),
                "",
            ),
            monotonic=lambda: 0,
            wait=waits.append,
        )
        == "complete"
    )
    assert waits == [2]


def test_wait_for_invocations_has_a_bounded_deadline() -> None:
    clock = iter([0, 300])
    assert (
        wait_for_test_invocations(
            ["still-running"],
            run=lambda command, **_kwargs: subprocess.CompletedProcess(
                command, 0, '{"invocation":[{"invocationStatus":"PARTIAL_INVOCATION_STATUS"}]}', ""
            ),
            monotonic=lambda: next(clock),
            wait=lambda _seconds: pytest.fail("the deadline elapsed"),
        )
        == "incomplete"
    )


def test_failed_workflow_does_not_treat_missing_invocations_as_no_tests() -> None:
    states = iter([None, "PARTIAL_INVOCATION_STATUS", "COMPLETE_INVOCATION_STATUS"])
    waits: list[float] = []

    def fake_run(command: list[str | Path], **_kwargs: object) -> subprocess.CompletedProcess[str]:
        words = [str(part) for part in command]
        selected = words[words.index("status") + 1]
        if selected == "build":
            return subprocess.CompletedProcess(command, 0, "{}", "")
        state = next(states)
        return subprocess.CompletedProcess(
            command, 0, json.dumps({"invocation": [{"invocationStatus": state}] if state else []}), ""
        )

    assert (
        wait_for_test_invocations(
            ["test"],
            allow_build_only=True,
            build_invocation_id="build",
            run=fake_run,
            monotonic=lambda: 0,
            wait=waits.append,
        )
        == "complete"
    )
    assert waits == [2, 2]


def test_successful_build_only_run_has_no_visuals_without_waiting(
    monkeypatch: pytest.MonkeyPatch, publisher_run: PublisherRun
) -> None:
    publisher_run.config = replace(publisher_run.config, pull_request_head=None, check_external_id=None)

    def fake_run(command: list[str | Path], **_kwargs: object) -> subprocess.CompletedProcess[str]:
        words = [str(part) for part in command]
        selector = words[words.index("status") + 1]
        build_id = str(invocation_id(run_id="33060467222", attempt="1", role="build"))
        return subprocess.CompletedProcess(
            command,
            0,
            '{"invocation":[{"invocationStatus":"COMPLETE_INVOCATION_STATUS"}]}'
            if selector == build_id
            else '{"invocation":[]}',
            "",
        )

    forbid(monkeypatch, "collect_visual_tests", "upload_bundle", "write_baseline_pointers")

    publisher_run.publish(EmptyBucket(), run=fake_run)

    assert [check["conclusion"] for check in publisher_run.checks] == ["neutral"]


@pytest.mark.parametrize("pull_request_head", [None, PR_HEAD_REF])
def test_cancelled_run_closes_its_check_without_reading_or_publishing_artifacts(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, pull_request_head: str | None
) -> None:
    checks: list[dict[str, object]] = []
    github = FakePublisherGithub()
    create_github = Mock(return_value=github)
    monkeypatch.setattr("devinfra.pr_visuals.publisher.Github", create_github)
    monkeypatch.setattr("devinfra.pr_visuals.publisher.upsert_check_run", lambda **kwargs: checks.append(kwargs))
    forbid(
        monkeypatch,
        "find_reviewable_pull_request",
        "publish_pull_request_comment",
        "wait_for_test_invocations",
        "collect_visual_tests",
        "build_bundle",
        "upload_bundle",
        "write_baseline_pointers",
    )
    monkeypatch.setenv("GITHUB_TOKEN", "token")
    monkeypatch.setattr(
        "sys.argv",
        publisher_argv(
            tmp_path / "work",
            "--ci-conclusion",
            "cancelled",
            *(["--pull-request-head", pull_request_head] if pull_request_head else []),
        ),
    )

    monkeypatch.setattr(
        "devinfra.pr_visuals.publisher.boto3.client", lambda *_a, **_k: pytest.fail("S3 client created")
    )
    cli_main()

    assert len(checks) == 1
    assert checks[0]["conclusion"] == "cancelled"
    assert checks[0]["commit_sha"] == HEAD_SHA
    create_github.assert_called_once()
    assert checks[0]["github"] is github


def test_cli_supplies_an_explicit_s3_client_to_publication(monkeypatch: pytest.MonkeyPatch, tmp_path: Path) -> None:
    expected_client = EmptyBucket()
    observed: list[tuple[object, object, object]] = []
    github = FakePublisherGithub()
    create_github = Mock(return_value=github)
    monkeypatch.setattr("devinfra.pr_visuals.publisher.Github", create_github)
    monkeypatch.setenv("GITHUB_TOKEN", "token")
    monkeypatch.setattr("sys.argv", publisher_argv(tmp_path / "work"))
    monkeypatch.setattr(
        "devinfra.pr_visuals.publisher.boto3.client",
        lambda service, *, endpoint_url: (
            expected_client
            if (service, endpoint_url) == ("s3", "https://s3.example")
            else pytest.fail("unexpected S3 client configuration")
        ),
    )
    monkeypatch.setattr(
        "devinfra.pr_visuals.publisher.publish_visual_review",
        lambda config, *, run, client, github, workflow_url: observed.append((client, run, github)),
    )

    cli_main()

    create_github.assert_called_once()
    assert observed == [(expected_client, subprocess.run, github)]


def _publish_one_visual_target(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> tuple[CollectedVisualTest, EmptyBucket]:
    """The run's Bazel invocation holds one visual target, and the bucket holds nothing yet."""
    candidate = single_asset_test(tmp_path / "candidate", repository="agentydragon/ducktape")
    bucket = EmptyBucket()
    monkeypatch.setattr("devinfra.pr_visuals.publisher.collect_visual_tests", lambda *_args, **_kwargs: [candidate])
    monkeypatch.setattr("devinfra.pr_visuals.publisher.upload_bundle", lambda *_args, **_kwargs: None)
    return candidate, bucket


def test_a_pr_run_publishes_to_the_pr_its_head_ref_finds(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, publisher_run: PublisherRun
) -> None:
    """The PR and its base commit come from the lookup, never from the run's event. The run then comments
    on that PR, compares against that base and — being a PR run — leaves the devel baseline pointers alone."""
    base_sha = "c" * 40
    lookups: list[dict[str, object]] = []

    def find(**kwargs: object) -> PullRequestRef:
        lookups.append(kwargs)
        return PullRequestRef(number=8733, base_sha=base_sha)

    candidate = single_asset_test(tmp_path / "candidate", repository="agentydragon/ducktape")
    bucket = EmptyBucket()
    run = Mock(wraps=publisher_run.command_runner)
    collect = Mock(return_value=[candidate])
    upload = Mock()
    monkeypatch.setattr("devinfra.pr_visuals.publisher.collect_visual_tests", collect)
    monkeypatch.setattr("devinfra.pr_visuals.publisher.upload_bundle", upload)
    monkeypatch.setattr("devinfra.pr_visuals.publisher.find_reviewable_pull_request", find)
    forbid(monkeypatch, "write_baseline_pointers")

    publisher_run.publish(bucket, run=run)

    assert any("invocation" in call.args[0] and "status" in call.args[0] for call in run.call_args_list)
    collect.assert_called_once()
    assert collect.call_args.kwargs["repository"] == "agentydragon/ducktape"
    assert collect.call_args.kwargs["run"] is run
    upload.assert_called_once()
    assert upload.call_args.kwargs["client"] is bucket
    assert [(lookup["head"], lookup["head_sha"]) for lookup in lookups] == [(PR_HEAD_REF, HEAD_SHA)] * 2
    assert [comment["pull_request"] for comment in publisher_run.comments] == [8733]
    github = publisher_run.github
    assert all(lookup["github"] is github for lookup in lookups)
    assert all(comment["github"] is github for comment in publisher_run.comments)
    assert all(check["github"] is github for check in publisher_run.checks)
    assert bucket.requested[:2] == [
        f"reviews-test-outputs/{base_sha}/tests/{candidate.slug}/metadata.json",
        f"baselines/reviews-test-outputs/{candidate.slug}.json",
    ]
    assert [check["conclusion"] for check in publisher_run.checks] == ["success", "success"]


@pytest.mark.parametrize("current", [None, PullRequestRef(number=9999, base_sha="c" * 40)])
def test_a_pr_that_changes_during_publication_does_not_get_a_stale_comment(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, publisher_run: PublisherRun, current: PullRequestRef | None
) -> None:
    _, bucket = _publish_one_visual_target(monkeypatch, tmp_path)
    lookups = iter([PullRequestRef(number=8733, base_sha="c" * 40), current])
    monkeypatch.setattr("devinfra.pr_visuals.publisher.find_reviewable_pull_request", lambda **_kwargs: next(lookups))
    forbid(monkeypatch, "write_baseline_pointers")

    publisher_run.publish(bucket)

    assert publisher_run.comments == []
    assert [check["conclusion"] for check in publisher_run.checks] == ["success", "success"]


def test_successful_pr_run_without_visuals_reports_no_visual_state(
    monkeypatch: pytest.MonkeyPatch, publisher_run: PublisherRun
) -> None:
    monkeypatch.setattr(
        "devinfra.pr_visuals.publisher.find_reviewable_pull_request",
        lambda **_kwargs: PullRequestRef(number=8733, base_sha="c" * 40),
    )

    publisher_run.publish(EmptyBucket())

    assert len(publisher_run.comments) == 1
    assert publisher_run.comments[0]["pull_request"] == 8733
    update = publisher_run.comments[0]["update"]
    assert isinstance(update, CommentUpdate)
    assert update.state == CommentState(commit_sha=HEAD_SHA, kind="no_visual", ci_conclusion="success")
    assert [check["conclusion"] for check in publisher_run.checks] == ["neutral"]


def test_a_devel_push_run_advances_the_baseline_pointers_and_looks_up_no_pr(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, publisher_run: PublisherRun
) -> None:
    candidate, bucket = _publish_one_visual_target(monkeypatch, tmp_path)
    pointers: list[list[str]] = []
    monkeypatch.setattr(
        "devinfra.pr_visuals.publisher.write_baseline_pointers", lambda slugs, **_kwargs: pointers.append(slugs)
    )
    forbid(monkeypatch, "find_reviewable_pull_request")
    publisher_run.config = replace(publisher_run.config, pull_request_head=None, check_external_id=None)

    publisher_run.publish(bucket)

    assert pointers == [[candidate.slug]]
    assert publisher_run.comments == []
    assert [check["conclusion"] for check in publisher_run.checks] == ["success"]


def test_a_pr_run_whose_commit_is_no_longer_a_pr_head_only_closes_its_check(
    monkeypatch: pytest.MonkeyPatch, publisher_run: PublisherRun
) -> None:
    monkeypatch.setattr("devinfra.pr_visuals.publisher.find_reviewable_pull_request", lambda **_kwargs: None)
    forbid(monkeypatch, "collect_visual_tests", "publish_pull_request_comment", "write_baseline_pointers")

    publisher_run.publish(EmptyBucket())

    assert [(check["conclusion"], check["external_id"]) for check in publisher_run.checks] == [("neutral", PR_CHECK_ID)]
    assert publisher_run.comments == []


@pytest.mark.parametrize("readiness", ["incomplete", "complete"])
def test_a_superseded_attempt_skips_its_check_and_leaves_the_rerun_comment(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, publisher_run: PublisherRun, readiness: str
) -> None:
    # A failed attempt's publication outlives a quick rerun: it waits out its abandoned
    # invocation (#21135, #21137), then must not report over the rerun.
    monkeypatch.setattr(
        "devinfra.pr_visuals.publisher.find_reviewable_pull_request", lambda **_k: PullRequestRef(8733, "c" * 40)
    )
    monkeypatch.setattr("devinfra.pr_visuals.publisher.wait_for_test_invocations", lambda *_a, **_k: readiness)
    monkeypatch.setattr("devinfra.pr_visuals.publisher.list_ci_failures", lambda *_a, **_k: [])
    bucket: object = EmptyBucket()
    if readiness == "complete":
        _, bucket = _publish_one_visual_target(monkeypatch, tmp_path)
    publisher_run.github.get_repo.return_value.get_workflow_run.return_value.jobs.return_value = [
        bazel_job(1, executed_in=1, conclusion="failure")
    ]
    publisher_run.config = replace(publisher_run.config, ci_conclusion="failure")
    publisher_run.superseded_by = 2

    if readiness == "incomplete":
        with pytest.raises(RuntimeError, match="did not complete"):
            publisher_run.publish(bucket)
    else:
        publisher_run.publish(bucket)

    assert [(check["conclusion"], check.get("external_id")) for check in publisher_run.checks] == [
        ("skipped", PR_CHECK_ID)
    ]
    assert publisher_run.comments == []


def test_a_failed_pr_lookup_fails_the_check_instead_of_leaving_it_in_progress(
    monkeypatch: pytest.MonkeyPatch, publisher_run: PublisherRun
) -> None:
    def ambiguous(**_kwargs: str) -> NoReturn:
        raise ValueError("Expected exactly one item in iterable, but got two")

    monkeypatch.setattr("devinfra.pr_visuals.publisher.find_reviewable_pull_request", ambiguous)
    forbid(monkeypatch, "collect_visual_tests", "write_baseline_pointers")

    with pytest.raises(ValueError, match="Expected exactly one"):
        publisher_run.publish(EmptyBucket())

    assert [(check["conclusion"], check["external_id"]) for check in publisher_run.checks] == [("failure", PR_CHECK_ID)]
    assert publisher_run.comments == [], "with no PR identified there is nowhere to comment"


def test_pr_recheck_failure_preserves_processing_error_and_completes_check(
    monkeypatch: pytest.MonkeyPatch, publisher_run: PublisherRun
) -> None:
    lookups = 0

    def find(**_kwargs: str) -> PullRequestRef:
        nonlocal lookups
        lookups += 1
        if lookups == 2:
            raise LookupError("PR recheck failed")
        return PullRequestRef(number=8733, base_sha="c" * 40)

    def fail_download(*_args: object, **_kwargs: object) -> NoReturn:
        raise RuntimeError("visual collection failed")

    monkeypatch.setattr("devinfra.pr_visuals.publisher.find_reviewable_pull_request", find)
    monkeypatch.setattr("devinfra.pr_visuals.publisher.collect_visual_tests", fail_download)

    with pytest.raises(RuntimeError, match="visual collection failed") as raised:
        publisher_run.publish(EmptyBucket())

    assert lookups == 2
    assert isinstance(raised.value.__cause__, ExceptionGroup)
    assert [type(error) for error in raised.value.__cause__.exceptions] == [LookupError]
    assert publisher_run.comments == []
    assert [check["conclusion"] for check in publisher_run.checks] == ["failure"]


def test_comment_failure_marks_final_check_failed_and_raises(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, publisher_run: PublisherRun
) -> None:
    _, bucket = _publish_one_visual_target(monkeypatch, tmp_path)
    monkeypatch.setattr(
        "devinfra.pr_visuals.publisher.find_reviewable_pull_request",
        lambda **_kwargs: PullRequestRef(number=8733, base_sha="c" * 40),
    )

    def fail_comment(**_kwargs: object) -> NoReturn:
        raise OSError("comment write failed")

    monkeypatch.setattr("devinfra.pr_visuals.publisher.publish_pull_request_comment", fail_comment)

    with pytest.raises(ExceptionGroup) as raised:
        publisher_run.publish(bucket)

    assert [type(error) for error in raised.value.exceptions] == [OSError]
    assert [check["conclusion"] for check in publisher_run.checks] == ["success", "failure"]
    assert "reporting failed" in str(publisher_run.checks[-1]["summary"])


def test_diff_check_failure_still_comments_and_completes_final_check(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, publisher_run: PublisherRun
) -> None:
    _, bucket = _publish_one_visual_target(monkeypatch, tmp_path)
    monkeypatch.setattr(
        "devinfra.pr_visuals.publisher.find_reviewable_pull_request",
        lambda **_kwargs: PullRequestRef(number=8733, base_sha="c" * 40),
    )

    def update_check(**kwargs: object) -> None:
        if kwargs.get("name") == "PR visual diffs":
            raise ConnectionError("diff check write failed")
        publisher_run.checks.append(kwargs)

    monkeypatch.setattr("devinfra.pr_visuals.publisher.upsert_check_run", update_check)

    with pytest.raises(ExceptionGroup) as raised:
        publisher_run.publish(bucket)

    assert [type(error) for error in raised.value.exceptions] == [ConnectionError]
    assert [comment["pull_request"] for comment in publisher_run.comments] == [8733]
    assert [check["conclusion"] for check in publisher_run.checks] == ["failure"]


def test_processing_error_survives_comment_and_check_failures(
    monkeypatch: pytest.MonkeyPatch, publisher_run: PublisherRun
) -> None:
    attempts: list[str] = []
    monkeypatch.setattr(
        "devinfra.pr_visuals.publisher.find_reviewable_pull_request",
        lambda **_kwargs: PullRequestRef(number=8733, base_sha="c" * 40),
    )

    def fail_download(*_args: object, **_kwargs: object) -> NoReturn:
        raise RuntimeError("visual collection failed")

    def fail_comment(**_kwargs: object) -> NoReturn:
        attempts.append("comment")
        raise OSError("comment write failed")

    def fail_check(**_kwargs: object) -> NoReturn:
        attempts.append("check")
        raise ConnectionError("check write failed")

    monkeypatch.setattr("devinfra.pr_visuals.publisher.collect_visual_tests", fail_download)
    monkeypatch.setattr("devinfra.pr_visuals.publisher.publish_pull_request_comment", fail_comment)
    monkeypatch.setattr("devinfra.pr_visuals.publisher.upsert_check_run", fail_check)

    with pytest.raises(RuntimeError, match="visual collection failed") as raised:
        publisher_run.publish(EmptyBucket())

    assert attempts == ["comment", "check"]
    assert isinstance(raised.value.__cause__, ExceptionGroup)
    assert [type(error) for error in raised.value.__cause__.exceptions] == [OSError, ConnectionError]


if __name__ == "__main__":
    pytest_bazel.main()
