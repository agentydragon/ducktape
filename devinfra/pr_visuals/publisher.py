"""Publish immutable visual-review bundles from Bazel tests run by trusted CI."""

from __future__ import annotations

import argparse
import json
import logging
import os
import subprocess
import time
from collections.abc import Callable, Sequence
from dataclasses import dataclass, field
from pathlib import Path
from threading import Event
from typing import TYPE_CHECKING, Literal

import boto3
from github import Auth, Github
from more_itertools import one

from devinfra.buildbuddy.ci.invocation_ids import invocation_id
from devinfra.pr_visuals.artifacts import Runner
from devinfra.pr_visuals.baseline import BaselineSource, S3BaselineSource, resolve_baseline, write_baseline_pointers
from devinfra.pr_visuals.bundle import (
    build_bundle,
    collect_visual_tests,
    materialize_visual_tests,
    required_candidate_pixels,
    upload_bundle,
)
from devinfra.pr_visuals.check_run import upsert_check_run
from devinfra.pr_visuals.comment_publishing import CommentUpdate, publish_pull_request_comment
from devinfra.pr_visuals.github_comment import (
    CommentState,
    ci_failure_summary,
    error_comment_body,
    no_visual_comment_body,
    success_comment_body,
)
from devinfra.pr_visuals.metadata import REVIEW_PREFIX, ReviewBundleMetadata, ReviewTest
from devinfra.pr_visuals.pull_request import find_reviewable_pull_request
from devinfra.pr_visuals.render_common import classification_totals
from devinfra.pr_visuals.targets import list_ci_failures

if TYPE_CHECKING:
    from types_boto3_s3.client import S3Client

logger = logging.getLogger(__name__)


@dataclass(frozen=True)
class PublicationConfig:
    ci_run_id: str
    ci_run_attempt: str
    work_dir: Path
    sha: str
    repository: str
    bucket: str
    public_base_url: str
    pull_request_head: str | None
    check_external_id: str | None
    ci_conclusion: str
    ci_details_url: str | None


INVOCATION_WAIT_SECONDS = 300


INVOCATION_POLL_SECONDS = 2


def wait_for_test_invocations(
    invocations: list[str],
    *,
    bbapi: Path = Path("bbapi"),
    run: Runner = subprocess.run,
    bazel_job_succeeded: bool = False,
    allow_build_only: bool = False,
    build_invocation_id: str | None = None,
    monotonic: Callable[[], float] = time.monotonic,
    wait: Callable[[float], object] | None = None,
) -> Literal["complete", "absent", "incomplete"]:
    """Wait for BuildBuddy to finish streaming known invocations before listing artifacts.

    A successful Bazel job can have no invocation when no targets were
    affected. A completed build with no test invocation proves Bazel selected no
    tests. A failed job alone cannot prove an absent remote
    invocation will not appear later.
    """

    def status(invocation: str) -> str | None:
        result = run(
            [bbapi, "--timeout", "30s", "invocation", "status", invocation, "--json"],
            check=False,
            text=True,
            capture_output=True,
        )
        if result.returncode != 0:
            raise RuntimeError(f"bbapi invocation status for {invocation} failed: {result.stderr.strip()}")
        found = json.loads(result.stdout).get("invocation") or []
        return found[0].get("invocationStatus") if found else None

    wait = wait or Event().wait
    deadline = monotonic() + INVOCATION_WAIT_SECONDS
    while True:
        observed = [status(invocation) for invocation in invocations]
        if all(item == "COMPLETE_INVOCATION_STATUS" for item in observed):
            return "complete"
        if all(item is None for item in observed) and (bazel_job_succeeded or allow_build_only):
            # bazel_ci.py skips `bazel test` when no tests are selected, then runs
            # the build. It can also skip both commands when nothing is affected.
            build_status = status(build_invocation_id) if build_invocation_id else None
            if (allow_build_only and build_status == "COMPLETE_INVOCATION_STATUS") or (
                bazel_job_succeeded and build_status is None
            ):
                return "absent"
        remaining = deadline - monotonic()
        if remaining <= 0:
            return "incomplete"
        wait(min(INVOCATION_POLL_SECONDS, remaining))


def diff_check(review_tests: list[ReviewTest]) -> tuple[Literal["success", "neutral"], str] | None:
    """Conclusion and summary for the `PR visual diffs` check-run.

    ``None`` when no target was compared against a baseline (devel pushes) —
    the check-run is simply absent then.
    Visual changes conclude ``neutral``, never ``failure``: the check is a
    review pointer, not a merge gate.
    """
    compared = [test for test in review_tests if test.merge_base_sha]
    if not compared:
        return None
    totals = classification_totals(review_tests)
    summary = (
        f"{totals.modified} modified, {totals.new} new, {totals.removed} removed, "
        f"{totals.unchanged} unchanged, {totals.unstable} unstable."
    )
    if incomplete := sum(1 for test in compared if test.issues):
        summary += f" {incomplete} target(s) have incomplete results."
    if fallbacks := sum(1 for test in compared if test.baseline_fallback):
        plural = "s" if fallbacks != 1 else ""
        summary += f" {fallbacks} target{plural} compared against the devel-latest fallback baseline."
    return (
        "neutral"
        if totals.modified + totals.removed + totals.unstable or any(t.issues for t in compared)
        else "success",
        summary,
    )


def current_workflow_url() -> str | None:
    server = os.environ.get("GITHUB_SERVER_URL")
    repository = os.environ.get("GITHUB_REPOSITORY")
    run_id = os.environ.get("GITHUB_RUN_ID")
    if not server or not repository or not run_id:
        return None
    return f"{server}/{repository}/actions/runs/{run_id}"


def parser() -> argparse.ArgumentParser:
    result = argparse.ArgumentParser()
    result.add_argument("--ci-run-id", required=True)
    result.add_argument("--ci-run-attempt", required=True)
    result.add_argument("--work-dir", type=Path, required=True)
    result.add_argument("--sha", required=True)
    result.add_argument("--repository", required=True)
    result.add_argument("--endpoint", required=True)
    result.add_argument("--bucket", required=True)
    result.add_argument("--public-base-url", required=True)
    result.add_argument(
        "--pull-request-head",
        help="OWNER:BRANCH of the PR this run was built for, whose number and base commit are looked up; "
        "absent for a devel push",
    )
    result.add_argument("--check-external-id")
    result.add_argument("--ci-conclusion", default="success")
    result.add_argument("--ci-details-url")
    return result


def _parse_cli(argv: Sequence[str] | None = None) -> tuple[PublicationConfig, str]:
    args = parser().parse_args(argv)
    return (
        PublicationConfig(
            ci_run_id=args.ci_run_id,
            ci_run_attempt=args.ci_run_attempt,
            work_dir=args.work_dir,
            sha=args.sha,
            repository=args.repository,
            bucket=args.bucket,
            public_base_url=args.public_base_url,
            pull_request_head=args.pull_request_head,
            check_external_id=args.check_external_id,
            ci_conclusion=args.ci_conclusion,
            ci_details_url=args.ci_details_url,
        ),
        args.endpoint,
    )


@dataclass(frozen=True)
class BazelJob:
    attempt: str
    conclusion: str


def bazel_job_for_attempt(config: PublicationConfig, *, github: Github) -> BazelJob:
    run = github.get_repo(config.repository).get_workflow_run(int(config.ci_run_id))
    name = "bazel-ci / Test & Build"
    jobs = [job for job in run.jobs(_filter="all") if job.name == name]
    attempt = int(config.ci_run_attempt)
    current = one(
        (job for job in jobs if job.run_attempt == attempt),
        too_short=ValueError(f"CI run {config.ci_run_id} attempt {attempt} has no {name} job"),
    )
    if current.conclusion is None:
        raise ValueError(f"{name} has no conclusion for CI run {config.ci_run_id} attempt {attempt}")
    # Rerunning failed jobs copies successful jobs with new IDs and attempt numbers.
    # Their execution timestamps survive. Find the execution in this run's history.
    producer = min(
        job.run_attempt
        for job in jobs
        if job.run_attempt <= attempt
        and job.started_at == current.started_at
        and job.completed_at == current.completed_at
        and job.conclusion == current.conclusion
    )
    return BazelJob(str(producer), current.conclusion)


@dataclass
class PublicationResult:
    summary: str = "No tests executed by Bazel CI exposed screenshot output records."
    conclusion: Literal["success", "failure", "neutral", "skipped"] = "neutral"
    comment: CommentUpdate | None = None
    details_url: str | None = None
    ci_failures: list[str] = field(default_factory=list)
    bazel_conclusion: str | None = None
    pull_request: int | None = None
    diff: tuple[Literal["success", "neutral"], str] | None = None


def _publish(
    config: PublicationConfig,
    *,
    github: Github,
    workflow_url: str | None,
    result: PublicationResult,
    run: Runner,
    client: S3Client,
) -> None:
    base_sha: str | None = None
    if config.pull_request_head:
        logger.info("Resolving pull request")
        found = find_reviewable_pull_request(
            github=github, repository=config.repository, head=config.pull_request_head, head_sha=config.sha
        )
        if found is None:
            result.summary = "No open or merged pull request has this head commit; nothing to review."
            print(result.summary)
            return
        result.pull_request, base_sha = found.number, found.base_sha
    bazel_job = bazel_job_for_attempt(config, github=github)
    result.bazel_conclusion = bazel_job.conclusion
    test_id = str(invocation_id(run_id=config.ci_run_id, attempt=bazel_job.attempt, role="test"))
    build_id = str(invocation_id(run_id=config.ci_run_id, attempt=bazel_job.attempt, role="build"))
    logger.info("Waiting for test invocation %s", test_id)
    readiness = wait_for_test_invocations(
        [test_id],
        bazel_job_succeeded=bazel_job.conclusion == "success",
        allow_build_only=bazel_job.conclusion in ("success", "failure"),
        build_invocation_id=build_id,
        run=run,
    )
    logger.info("Test invocation readiness: %s", readiness)
    if readiness == "incomplete":
        raise RuntimeError("Bazel test invocation did not complete before visual publication")
    if bazel_job.conclusion != "success":
        result.ci_failures = list_ci_failures([test_id, build_id], run=run)
    tests = (
        collect_visual_tests([test_id], config.work_dir / "tests", repository=config.repository, run=run)
        if readiness == "complete"
        else []
    )
    github_output = os.environ.get("GITHUB_OUTPUT")
    if github_output:
        with Path(github_output).open("a") as output:
            output.write(f"found={'true' if tests else 'false'}\n")
    if not tests:
        result.summary += ci_failure_summary(bazel_job.conclusion, result.ci_failures)
        comment_state = CommentState(commit_sha=config.sha, kind="no_visual", ci_conclusion=bazel_job.conclusion)
        no_visual_body = no_visual_comment_body(
            repository=config.repository,
            commit_sha=comment_state.commit_sha,
            ci_conclusion=comment_state.ci_conclusion,
            ci_failures=result.ci_failures,
            details_url=config.ci_details_url or workflow_url,
        )
        result.comment = CommentUpdate(body=no_visual_body, state=comment_state)
        print(f"{result.summary} Skipping publication.")
        return

    baseline_source: BaselineSource | None = None
    if base_sha:
        baseline_source = S3BaselineSource(client=client, bucket=config.bucket)
    resolved_baselines = (
        {test.slug: resolve_baseline(test.slug, base_sha, baseline_source) for test in tests}
        if base_sha and baseline_source is not None
        else None
    )
    image_materialization = materialize_visual_tests(
        tests, run=run, required_pixel_digests=required_candidate_pixels(tests, resolved_baselines)
    )
    logger.info("Building review for %d targets; baseline comparison: %s", len(tests), bool(base_sha))
    bundle = build_bundle(
        tests,
        config.work_dir / "site",
        commit_sha=config.sha,
        repository=config.repository,
        base_sha=base_sha,
        baseline_source=baseline_source,
        resolved_baselines=resolved_baselines,
        image_materialization=image_materialization,
    )
    review_key = f"{REVIEW_PREFIX}/{config.sha}"
    upload_bundle(
        bundle,
        staged_image_root=config.work_dir / "site",
        bucket=config.bucket,
        key=review_key,
        client=client,
        image_materialization=image_materialization,
        run=run,
    )
    review_tests = ReviewBundleMetadata.model_validate_json((bundle / "metadata.json").read_text()).tests
    if not base_sha:
        # Devel push: advance the mutable per-target fallback pointers now
        # that this commit's immutable bundle is fully uploaded and the
        # invocation is confirmed complete.
        slugs = [test.slug for test in review_tests if test.baseline_eligible]
        logger.info("Updating %d baseline pointers", len(slugs))
        write_baseline_pointers(slugs, commit_sha=config.sha, bucket=config.bucket, client=client)
    public_url = f"{config.public_base_url.rstrip('/')}/{review_key}/"
    if base_sha:
        totals = classification_totals(review_tests)
        result.summary = (
            f"{len(tests)} target{'s' if len(tests) != 1 else ''} · {totals.modified} modified, "
            f"{totals.new} new, {totals.removed} removed, {totals.unchanged} unchanged, "
            f"{totals.unstable} unstable."
        )
    else:
        result.summary = f"{len(tests)} Bazel test target{'s' if len(tests) != 1 else ''} produced visual artifacts."
    comment_state = CommentState(commit_sha=config.sha, kind="published", ci_conclusion=bazel_job.conclusion)
    result.comment = CommentUpdate(
        body=success_comment_body(
            repository=config.repository,
            commit_sha=comment_state.commit_sha,
            url=public_url,
            review_tests=review_tests,
            base_sha=base_sha,
            ci_conclusion=comment_state.ci_conclusion,
            ci_failures=result.ci_failures,
            ci_details_url=config.ci_details_url or workflow_url,
        ),
        state=comment_state,
    )
    result.summary += ci_failure_summary(bazel_job.conclusion, result.ci_failures)
    if incomplete := sum(1 for test in review_tests if test.issues):
        result.summary += f" {incomplete} target(s) have incomplete or non-comparable results."
    result.conclusion = "neutral" if any(test.issues for test in review_tests) else "success"
    result.details_url = f"{public_url}index.html"
    result.diff = diff_check(review_tests)


def superseding_attempt(config: PublicationConfig, *, github: Github) -> int | None:
    """The CI run's current attempt, when a rerun has replaced the one being published."""
    current = github.get_repo(config.repository).get_workflow_run(int(config.ci_run_id)).run_attempt
    return current if current > int(config.ci_run_attempt) else None


def _report(config: PublicationConfig, *, github: Github, result: PublicationResult) -> list[Exception]:
    errors: list[Exception] = []
    # A failed attempt's publication waits out its abandoned invocation, so it often
    # finishes after a rerun has already reported this head. Its stale verdict must not
    # replace the rerun's comment or diff check.
    try:
        newer = superseding_attempt(config, github=github)
    except Exception:
        # Reporting this attempt's own verdict is the pre-rerun behavior; keep it.
        logger.exception("Could not read the CI run's current attempt")
        newer = None
    if newer is not None:
        logger.info("CI attempt %s superseded attempt %s", newer, config.ci_run_attempt)
        result.conclusion = "skipped"
        result.summary = f"Superseded by CI attempt {newer}, which reports this head's visual review."
        result.diff = None
        result.comment = None
    logger.info("Updating review comment and check")
    if result.diff is not None:
        diff_conclusion, diff_summary = result.diff
        try:
            upsert_check_run(
                github=github,
                repository=config.repository,
                commit_sha=config.sha,
                status="completed",
                conclusion=diff_conclusion,
                summary=diff_summary,
                details_url=result.details_url,
                name="PR visual diffs",
            )
        except Exception as error:
            logger.exception("Could not update the visual diff check")
            errors.append(error)
    comment_pr = result.pull_request
    if comment_pr is not None and result.comment is not None and config.pull_request_head is not None:
        # Rendering/uploading may outlast another push or PR closure. Recheck
        # before updating the singleton comment; immutable bundles stay useful.
        try:
            current = find_reviewable_pull_request(
                github=github, repository=config.repository, head=config.pull_request_head, head_sha=config.sha
            )
        except Exception as error:
            logger.exception("Could not recheck the pull request before commenting")
            errors.append(error)
            comment_pr = None
        else:
            if current is None or current.number != comment_pr:
                comment_pr = None
    if comment_pr is not None and result.comment is not None and config.pull_request_head is not None:
        try:
            publish_pull_request_comment(
                github=github, repository=config.repository, pull_request=comment_pr, update=result.comment
            )
        except Exception as error:
            logger.exception("Could not update the pull request comment")
            errors.append(error)
    if errors:
        result.conclusion = "failure"
        result.summary += " Pull request review reporting failed."
    try:
        upsert_check_run(
            github=github,
            repository=config.repository,
            commit_sha=config.sha,
            status="completed",
            conclusion=result.conclusion,
            summary=result.summary,
            details_url=result.details_url,
            external_id=config.check_external_id,
        )
    except Exception as error:
        logger.exception("Could not complete the visual review check")
        errors.append(error)
    logger.info("Visual publication finished: %s", result.conclusion)
    return errors


def publish_visual_review(
    config: PublicationConfig, *, run: Runner, client: S3Client, github: Github, workflow_url: str | None
) -> None:
    result = PublicationResult(details_url=config.ci_details_url or workflow_url)

    try:
        _publish(config, github=github, workflow_url=workflow_url, result=result, run=run, client=client)
    except Exception as error:
        result.summary = str(error)
        result.conclusion = "failure"
        reporting_errors: list[Exception] = []
        if result.bazel_conclusion is not None:
            result.summary += ci_failure_summary(result.bazel_conclusion, result.ci_failures)
            try:
                comment_state = CommentState(
                    commit_sha=config.sha, kind="failure", ci_conclusion=result.bazel_conclusion
                )
                result.comment = CommentUpdate(
                    body=error_comment_body(
                        repository=config.repository,
                        commit_sha=comment_state.commit_sha,
                        error=error,
                        ci_conclusion=comment_state.ci_conclusion,
                        ci_failures=result.ci_failures,
                        ci_details_url=config.ci_details_url or workflow_url,
                    ),
                    state=comment_state,
                )
            except Exception as rendering_error:
                logger.exception("Could not render the failure comment")
                reporting_errors.append(rendering_error)
        reporting_errors.extend(_report(config, github=github, result=result))
        if reporting_errors:
            raise error from ExceptionGroup("Visual review reporting failed", reporting_errors)
        raise
    reporting_errors = _report(config, github=github, result=result)
    if reporting_errors:
        raise ExceptionGroup("Visual review reporting failed", reporting_errors)


def main() -> None:
    logging.basicConfig(level=logging.INFO, format="%(name)s: %(message)s")
    config, endpoint = _parse_cli()
    token = os.environ.get("GITHUB_TOKEN")
    if not token:
        raise ValueError("GITHUB_TOKEN is required to publish the visual-review check run")
    workflow_url = current_workflow_url()
    with Github(auth=Auth.Token(token)) as github:
        if config.ci_conclusion == "cancelled":
            # Close an announced check without reading BuildBuddy or constructing an S3 client.
            upsert_check_run(
                github=github,
                repository=config.repository,
                commit_sha=config.sha,
                status="completed",
                conclusion="cancelled",
                summary="Bazel CI was cancelled; visual publication stopped.",
                details_url=config.ci_details_url or workflow_url,
                external_id=config.check_external_id,
            )
            return
        publish_visual_review(
            config,
            run=subprocess.run,
            client=boto3.client("s3", endpoint_url=endpoint),
            github=github,
            workflow_url=workflow_url,
        )
