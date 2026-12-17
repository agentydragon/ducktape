"""What an invocation's targets did, read from BuildBuddy rather than scraped from a console.

`bbapi target <invocation> --json` is the structured form of the per-target lines Bazel prints,
and it carries what those lines do not: how many shards a target ran on, and the wall-clock
window its runs occupied. That window is the number `size` has to cover, because Bazel's timeout
applies to each shard rather than to their sum.
"""

from __future__ import annotations

import json
import subprocess
from dataclasses import dataclass
from datetime import datetime, timedelta
from pathlib import Path

from pydantic import BaseModel, ConfigDict
from pydantic.alias_generators import to_camel

from devinfra.pr_visuals.artifacts import INVOCATION_ABSENT, Runner


class _BuildBuddyModel(BaseModel):
    model_config = ConfigDict(alias_generator=to_camel)


class TestSummary(_BuildBuddyModel):
    """The test half of a target's row. A target that was only built has none."""

    # Absent for an unsharded target, which is one shard.
    shard_count: int = 1
    first_start_time: datetime
    last_stop_time: datetime

    @property
    def wall_time(self) -> timedelta:
        """How long the target occupied with its shards running in parallel.

        This rather than the listing's own `totalRunDuration`, which sums them: four 10s shards
        report 40s there, while each one only ever had to finish inside the timeout alone.
        """
        return self.last_stop_time - self.first_start_time


class TargetMetadata(_BuildBuddyModel):
    label: str


class Target(_BuildBuddyModel):
    """One row of the listing, which is not always a run.

    A target contributes several rows: one naming its output files, one for its build, and -- if
    it is a test -- one for its test run. Only the last has both a status and a test summary, so
    a row carrying neither is one of the others rather than a malformed run.
    """

    metadata: TargetMetadata
    # BuildBuddy's own vocabulary (PASSED, FAILED, BUILT, ...), carried verbatim because nothing
    # here dispatches on it -- it is reported so a reader can see a run that did not pass, while
    # a status BuildBuddy adds tomorrow prints rather than failing a measurement run.
    status: str | None = None
    test_summary: TestSummary | None = None


class TargetGroup(_BuildBuddyModel):
    # bbapi omits the key rather than sending an empty list.
    targets: list[Target] = []


class TargetListing(_BuildBuddyModel):
    target_groups: list[TargetGroup] = []


@dataclass(frozen=True)
class TestRun:
    """One target's test run in one invocation: what it was, how it ended, and what it cost."""

    label: str
    status: str
    summary: TestSummary


def _target_listing_json(invocation: str, *, bbapi: Path, run: Runner, label: str | None = None) -> str:
    command: list[str | Path] = [bbapi, "target", invocation, "--json"]
    if label is not None:
        command.extend(["--label", label])
    result = run(command, check=False, text=True, capture_output=True)
    result.check_returncode()
    return result.stdout


def _listing(invocation: str, *, bbapi: Path, run: Runner, label: str | None = None) -> list[TestRun] | None:
    try:
        body = _target_listing_json(invocation, bbapi=bbapi, run=run, label=label)
    except subprocess.CalledProcessError as error:
        detail = (error.stderr or "").strip()
        if INVOCATION_ABSENT in detail:
            return None
        raise RuntimeError(f"listing targets of {invocation} failed: {detail or error}") from error
    listing = TargetListing.model_validate_json(body)
    return [
        TestRun(target.metadata.label, target.status, target.test_summary)
        for group in listing.target_groups
        for target in group.targets
        if target.test_summary is not None and target.status is not None
    ]


def list_test_runs(
    invocation: str, expected: list[str], *, bbapi: Path = Path("bbapi"), run: Runner = subprocess.run
) -> list[TestRun] | None:
    """Every target in `invocation` that ran as a test, including the ones the listing truncates.

    The listing also carries each target's file and build rows; the test summary is what marks
    the one row that actually ran, and the others have nothing to say about duration.

    Gotcha: the bulk listing is capped -- it answered with exactly twelve targets per group for a
    fifteen-target sweep, and offered no page token to say so. The missing three were simply the
    last alphabetically, so a report built on it alone silently omits whatever sorts late. Asking
    for those by `--label` returns them, so `expected` is what turns a truncated answer into a
    complete one.
    """
    runs = _listing(invocation, bbapi=bbapi, run=run)
    if runs is None:
        return None
    missing = sorted(set(expected) - {test_run.label for test_run in runs})
    for label in missing:
        additional_runs = _listing(invocation, bbapi=bbapi, run=run, label=label)
        if additional_runs is None:
            return None
        runs.extend(additional_runs)
    return runs


def list_ci_failures(invocations: list[str], *, bbapi: Path = Path("bbapi"), run: Runner = subprocess.run) -> list[str]:
    """Return failed Bazel target labels, best-effort, from linked invocations.

    A failed ``bazel test`` still uploads the artifacts for targets that completed
    before the failure.  BuildBuddy's target summaries are the durable source for
    identifying the targets that did not complete successfully; individual linked
    invocations may disappear before the publisher gets to them, so an unavailable
    query is intentionally not fatal to visual publication.
    """
    failures: set[str] = set()
    for invocation in invocations:
        try:
            payload = json.loads(_target_listing_json(invocation, bbapi=bbapi, run=run))
        except subprocess.CalledProcessError, json.JSONDecodeError:
            continue
        groups = payload.get("targetGroups") if isinstance(payload, dict) else None
        if not isinstance(groups, list):
            continue
        for group in groups:
            targets = group.get("targets") if isinstance(group, dict) else None
            if not isinstance(targets, list):
                continue
            for target in targets:
                if not isinstance(target, dict):
                    continue
                if target.get("status") == "FAILED":
                    metadata = target.get("metadata")
                    label = metadata.get("label") if isinstance(metadata, dict) else None
                    if isinstance(label, str):
                        failures.add(label)
    return sorted(failures)
