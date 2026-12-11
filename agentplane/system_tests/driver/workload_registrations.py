"""Workload registrations, read from the fixture's disposable PolicyService database.

PolicyService's writer RPCs do not expose a registration's status (credential ID, URI, Secret name),
so tests read the row that holds it.
"""

import json
import re
from typing import Any

from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.fixture_database import fixture_sql

# Registration names are Kubernetes object names; checked before they enter a query.
_NAME = re.compile(r"[a-z0-9]([-a-z0-9.]*[a-z0-9])?")


async def policy_sql(cluster: Cluster, statement: str) -> str:
    return await fixture_sql(cluster, "policy", statement)


async def live_registration(cluster: Cluster, name: str) -> dict[str, Any]:
    """The live registration `name` in the fixture namespace, in its WorkloadCredential shape.

    Raises LookupError when it has none.
    """
    assert _NAME.fullmatch(name), name
    rows = json.loads(
        await policy_sql(
            cluster,
            f"""SELECT coalesce(json_agg(json_build_object('uid', uid, 'record', object)), '[]')
                FROM workload_registration
                WHERE namespace = '{cluster.namespace}' AND name = '{name}' AND NOT revoked""",
        )
    )
    if not rows:
        raise LookupError(f"no live workload registration {name=}")
    (row,) = rows
    record = row["record"]
    assert isinstance(record, dict)
    record["metadata"]["uid"] = row["uid"]
    return record
