"""Offline diagnostics and the fixture recycling guard run even without a serving API."""

import re

from agentplane.system_tests.driver.fixture_database import psql_command

# Environment names are Kubernetes object names; checked before they enter a query.
_NAME = re.compile(r"[a-z0-9]([-a-z0-9]*[a-z0-9])?")


def records_command(namespace: str, name: str | None = None) -> tuple[str, ...]:
    """kubectl arguments to read Environment identifiers and resource versions in name order."""
    assert _NAME.fullmatch(namespace), namespace
    where = f"namespace = '{namespace}'"
    if name is not None:
        assert _NAME.fullmatch(name), name
        where += f" AND name = '{name}'"
    query = f"""SELECT coalesce(json_agg(
                 json_build_object('name', name, 'uid', uid, 'resourceVersion', resource_version::text) ORDER BY name
               ), '[]')
               FROM environment_records.environment_record WHERE {where}"""
    return psql_command("session_dispatcher", query)
