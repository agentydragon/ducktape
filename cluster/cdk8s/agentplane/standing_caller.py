"""A standing workload's reviewed Identity and its component ServiceAccount reference."""

from __future__ import annotations

from dataclasses import dataclass
from uuid import UUID

from agentplane_m_policybinding_crds.works.allegedly.m.agentplane import PolicyBindingSpecForProviderSubject

from cluster.cdk8s.agentplane.subjects import ServiceAccountRef


@dataclass(frozen=True)
class StandingCaller:
    service_account: ServiceAccountRef
    # The `Identity`'s name, in the policy namespace.
    identity: str
    # Set when a caller must refer to a specific backend record, even if the name is reused.
    identity_uid: UUID | None = None

    def identity_subject(self) -> PolicyBindingSpecForProviderSubject:
        return PolicyBindingSpecForProviderSubject(identity_name=self.identity)

    def require_identity_uid(self) -> UUID:
        if self.identity_uid is None:
            raise ValueError(f"Standing caller {self.identity!r} requires an Identity UID pin")
        return self.identity_uid
