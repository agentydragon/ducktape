"""Workload registrations, read from the fixture's disposable PolicyService database.

PolicyService's writer RPCs do not expose a registration's status (credential ID, Secret name), so
tests read the row that holds it.
"""

import json
import re

from pydantic import BaseModel, ConfigDict

from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.fixture_database import psql_command

# Registration names are Kubernetes object names; checked before they enter a query.
_NAME = re.compile(r"[a-z0-9]([-a-z0-9.]*[a-z0-9])?")


class Registration(BaseModel):
    """A live registration's typed columns (agentplane/policy/internal/identitystore)."""

    model_config = ConfigDict(frozen=True, extra="forbid")

    uid: str
    namespace: str
    name: str
    subject_identity_name: str
    subject_identity_uid: str
    # The bound Pod, or a bound VMI's launcher Pod once named.
    pod_name: str | None
    pod_uid: str | None
    vmi_uid: str | None
    credential_id: str | None
    secret_name: str | None
    accepted_pod_uid: str | None
    accepted_vmi_uid: str | None
    ready: bool | None

    @property
    def uri(self) -> str:
        assert self.credential_id, self
        return f"spiffe://agentplane/{self.namespace}/{self.name}/{self.credential_id}"

    @property
    def bound_incarnation(self) -> tuple[str, str] | None:
        """The bound VMI or Pod, as ("vmi" | "pod", UID)."""
        if self.vmi_uid is not None:
            return ("vmi", self.vmi_uid)
        return None if self.pod_uid is None else ("pod", self.pod_uid)

    @property
    def accepted_incarnation(self) -> tuple[str, str] | None:
        """The incarnation the credential ID was accepted for, as bound_incarnation names it."""
        if self.accepted_vmi_uid is not None:
            return ("vmi", self.accepted_vmi_uid)
        return None if self.accepted_pod_uid is None else ("pod", self.accepted_pod_uid)


_COLUMNS = ", ".join(f"'{field}', {field}" for field in Registration.model_fields)


async def live_registration(cluster: Cluster, name: str) -> Registration:
    """The live registration `name` in the fixture namespace.

    Raises LookupError when it has none.
    """
    assert _NAME.fullmatch(name), name
    query = f"""SELECT coalesce(json_agg(json_build_object({_COLUMNS})), '[]')
                FROM workload_registration
                WHERE namespace = '{cluster.namespace}' AND name = '{name}' AND NOT revoked"""
    rows = json.loads(await cluster.kubectl(*psql_command("policy", query)))
    if not rows:
        raise LookupError(f"no live workload registration {name=}")
    (row,) = rows
    return Registration.model_validate(row)
