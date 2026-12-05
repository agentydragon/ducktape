"""Workload registrations, read from the fixture's disposable PolicyService database.

PolicyService's writer RPCs do not expose a registration's status (credential ID, URI, Secret name),
so tests read the row that holds it.
"""

import json
import re
from typing import Any

from agentplane.system_tests.driver.cluster import Cluster

# Registration names are Kubernetes object names; checked before they enter a query.
_NAME = re.compile(r"[a-z0-9]([-a-z0-9.]*[a-z0-9])?")


async def policy_sql(cluster: Cluster, statement: str) -> str:
    return await cluster.exec(
        "deployment/postgres",
        "psql",
        "--host=/tmp",
        "--username=fixture_admin",
        "--dbname=policy",
        "--no-psqlrc",
        "--tuples-only",
        "--no-align",
        "--set=ON_ERROR_STOP=1",
        "--command",
        statement,
    )


async def live_registration(cluster: Cluster, name: str) -> dict[str, Any]:
    """The live registration `name` in the fixture namespace, in its WorkloadCredential shape.

    Raises LookupError when it has none.
    """
    assert _NAME.fullmatch(name), name
    rows = json.loads(
        await policy_sql(
            cluster,
            f"""SELECT coalesce(jsonb_agg(jsonb_set(object, '{{metadata,uid}}', to_jsonb(uid::text))), '[]')
                FROM workload_registration
                WHERE namespace = '{cluster.namespace}' AND name = '{name}' AND NOT revoked""",
        )
    )
    if not rows:
        raise LookupError(f"no live workload registration {name=}")
    (row,) = rows
    assert isinstance(row, dict)
    return row
