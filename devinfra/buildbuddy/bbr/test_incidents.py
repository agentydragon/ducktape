"""Tests for devinfra.buildbuddy.bbr.incidents."""

import pytest_bazel

from devinfra.buildbuddy.bbr import incidents

INCIDENT = incidents.Incident(title="Test-only incident title", url="https://example.test/issues/1")


def test_notice_names_each_open_incident() -> None:
    notice = incidents.incident_notice(lambda: [INCIDENT])
    assert notice is not None
    assert INCIDENT.title in notice
    assert INCIDENT.url in notice


def test_no_notice_without_incidents() -> None:
    assert incidents.incident_notice(list) is None


def test_failed_lookup_is_reported_not_hidden() -> None:
    def fail() -> list[incidents.Incident]:
        raise OSError("network unreachable")

    notice = incidents.incident_notice(fail)
    assert notice is not None
    assert "could not check" in notice
    assert "network unreachable" in notice


def test_lookup_is_cached() -> None:
    calls: list[int] = []

    def fetch() -> list[incidents.Incident]:
        calls.append(1)
        return [INCIDENT]

    assert incidents.incident_notice(fetch) == incidents.incident_notice(fetch)
    assert len(calls) == 1


def test_failed_lookup_is_not_cached() -> None:
    def fail() -> list[incidents.Incident]:
        raise OSError("down")

    incidents.incident_notice(fail)
    assert incidents.incident_notice(lambda: [INCIDENT]) is not None


if __name__ == "__main__":
    pytest_bazel.main()
