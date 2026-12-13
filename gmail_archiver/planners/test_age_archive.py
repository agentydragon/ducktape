"""Tests for age-based archive planning."""

from datetime import UTC, datetime, timedelta
from types import SimpleNamespace
from typing import cast

import pytest
import pytest_bazel

from gmail_api.labels import SystemLabel
from gmail_archiver.inbox import GmailInbox
from gmail_archiver.models import Email
from gmail_archiver.plan import LABEL_AUTO_CLEANED, Plan
from gmail_archiver.planners import age_archive, anthem


def test_plan_age_archive_preserves_date_and_label_decisions(make_email, monkeypatch: pytest.MonkeyPatch) -> None:
    now = datetime(2025, 1, 10, tzinfo=UTC)
    cutoff = now - timedelta(days=7)
    monkeypatch.setattr(age_archive, "datetime", SimpleNamespace(now=lambda _: now))

    emails = [
        make_email(id="missing", label_ids=[SystemLabel.INBOX]),
        make_email(id="at-cutoff", label_ids=[SystemLabel.INBOX]),
        make_email(id="naive-old", label_ids=[SystemLabel.INBOX]),
        make_email(id="already-labeled-old", label_ids=[SystemLabel.INBOX, LABEL_AUTO_CLEANED]),
    ]
    dates = {
        "missing": None,
        "at-cutoff": cutoff,
        "naive-old": (cutoff - timedelta(microseconds=1)).replace(tzinfo=None),
        "already-labeled-old": cutoff - timedelta(seconds=1),
    }

    def fetch_messages(query: str) -> list[Email]:
        assert query == "label:receipts/test label:INBOX"
        return emails

    planner = age_archive.AgeArchivePlanner(
        name="test archive planner",
        label="receipts/test",
        days_threshold=7,
        date_of=lambda email: dates[email.id],
        missing_date_reason="No date found",
        archive_item_plural="receipts",
    )

    plan = planner.plan(cast(GmailInbox, SimpleNamespace(fetch_messages=fetch_messages)))

    assert plan.actions["missing"].action.reason == "No date found"
    assert not plan.actions["missing"].action.labels_to_add
    assert not plan.actions["missing"].action.labels_to_remove
    assert plan.actions["at-cutoff"].action.reason == "Too recent (within 7 days)"
    assert not plan.actions["at-cutoff"].action.labels_to_add
    assert not plan.actions["at-cutoff"].action.labels_to_remove
    assert plan.actions["naive-old"].action.reason == "Old enough (> 7 days)"
    assert plan.actions["naive-old"].action.labels_to_add == {LABEL_AUTO_CLEANED}
    assert plan.actions["naive-old"].action.labels_to_remove == {SystemLabel.INBOX}
    assert not plan.actions["already-labeled-old"].action.labels_to_add
    assert plan.actions["already-labeled-old"].action.labels_to_remove == {SystemLabel.INBOX}
    assert plan.messages == ["Archiving 2 old receipts (> 7 days)"]


def test_anthem_keeps_disputable_eobs_when_reimbursements_can_be_archived(
    make_email, monkeypatch: pytest.MonkeyPatch
) -> None:
    now = datetime(2025, 4, 1, tzinfo=UTC)
    monkeypatch.setattr(age_archive, "datetime", SimpleNamespace(now=lambda _: now))

    # Both Date headers are 90 days old. The older Gmail internal timestamp would archive both.
    def fetch_messages(query: str) -> list[Email]:
        message_id = {
            "label:insurance/anthem/eob label:INBOX": "eob",
            "label:insurance/anthem/reimbursement label:INBOX": "payment",
        }[query]
        return [
            make_email(
                id=message_id,
                date="Wed, 1 Jan 2025 00:00:00 +0000",
                internal_date=int((now - timedelta(days=200)).timestamp() * 1000),
                label_ids=[SystemLabel.INBOX],
            )
        ]

    inbox = cast(GmailInbox, SimpleNamespace(fetch_messages=fetch_messages))
    plan = Plan.merge([anthem.EOBS.plan(inbox), anthem.REIMBURSEMENTS.plan(inbox)])

    assert not plan.actions["eob"].action.labels_to_remove
    assert plan.actions["payment"].action.labels_to_remove == {SystemLabel.INBOX}
    assert plan.actions["payment"].planner_name == "Anthem reimbursements"


if __name__ == "__main__":
    pytest_bazel.main()
