"""Sandbox records, read from the fixture's Environments database.

The rows are the Sandbox records: no Sandbox custom resource exists. EnvironmentService's descriptor omits most of
the record, so diagnostics and cleanup checks read the row.
"""

import json
import re
from typing import Any

from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.fixture_database import psql_command

# Sandbox names are Kubernetes object names; checked before they enter a query.
_NAME = re.compile(r"[a-z0-9]([-a-z0-9]*[a-z0-9])?")


def records_command(namespace: str, name: str | None = None, *, shared: bool = False) -> tuple[str, ...]:
    """kubectl arguments to read Sandbox documents and resource versions in name order."""
    assert _NAME.fullmatch(namespace), namespace
    where = f"namespace = '{namespace}'"
    if name is not None:
        assert _NAME.fullmatch(name), name
        where += f" AND name = '{name}'"
    table = "environment_records.sandbox_record" if shared else "sandbox_record"
    query = f"""SELECT coalesce(json_agg(
                 json_build_object('object', object, 'resourceVersion', resource_version::text) ORDER BY name
               ), '[]')
               FROM {table} WHERE {where}"""
    return psql_command("session_dispatcher" if shared else "environments", query)


async def sandbox_records(cluster: Cluster, name: str | None = None) -> list[dict[str, Any]]:
    """The fixture namespace's Sandboxes, or the one named name, as their rows hold them."""
    rows = json.loads(
        await cluster.kubectl(*records_command(cluster.namespace, name, shared=cluster.shared_control_plane))
    )
    assert isinstance(rows, list)
    records = []
    for row in rows:
        record = row["object"]
        record["metadata"]["resourceVersion"] = row["resourceVersion"]
        records.append(record)
    return records


async def sandbox_record(cluster: Cluster, name: str) -> dict[str, Any] | None:
    """The Sandbox name in the fixture namespace as its row holds it, or None when it has no row."""
    rows = await sandbox_records(cluster, name)
    if not rows:
        return None
    (row,) = rows
    assert isinstance(row, dict)
    return row
