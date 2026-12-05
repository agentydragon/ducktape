"""Sandbox records, read from the fixture's Environments database.

The fixture runs `record_store.authoritative`: the rows are the Sandbox records, and no Sandbox custom resource
exists. EnvironmentService's descriptor omits most of the record, so diagnostics and cleanup checks read the row.
"""

import json
import re
from typing import Any

from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.fixture_database import fixture_sql

DATABASE = "environments"

# Sandbox names are Kubernetes object names; checked before they enter a query.
_NAME = re.compile(r"[a-z0-9]([-a-z0-9]*[a-z0-9])?")


def records_query(namespace: str, name: str | None = None) -> str:
    """The rows of namespace's Sandboxes, or of the one named name, as one JSON array in Kubernetes object shape."""
    assert _NAME.fullmatch(namespace), namespace
    where = f"namespace = '{namespace}'"
    if name is not None:
        assert _NAME.fullmatch(name), name
        where += f" AND name = '{name}'"
    return f"""SELECT coalesce(jsonb_agg(
                 jsonb_set(object, '{{metadata,resourceVersion}}', to_jsonb(resource_version::text)) ORDER BY name
               ), '[]')
               FROM sandbox_record WHERE {where}"""


async def sandbox_records(cluster: Cluster, name: str | None = None) -> list[dict[str, Any]]:
    """The fixture namespace's Sandboxes, or the one named name, as their rows hold them."""
    rows = json.loads(await fixture_sql(cluster, DATABASE, records_query(cluster.namespace, name)))
    assert isinstance(rows, list)
    return rows


async def sandbox_record(cluster: Cluster, name: str) -> dict[str, Any] | None:
    """The Sandbox name in the fixture namespace as its row holds it, or None when it has no row."""
    rows = await sandbox_records(cluster, name)
    if not rows:
        return None
    (row,) = rows
    assert isinstance(row, dict)
    return row
