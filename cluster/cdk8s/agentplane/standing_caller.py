"""A standing workload's reviewed Identity and its component ServiceAccount reference."""

from __future__ import annotations

from dataclasses import dataclass

from agentplane_m_policybinding_crds.works.allegedly.m.agentplane import (
    PolicyBindingSpecForProviderSubject,
    PolicyBindingSpecForProviderSubjectIdentity,
)

from agentplane.subjects import ServiceAccountRef


@dataclass(frozen=True)
class StandingCaller:
    service_account: ServiceAccountRef
    # The `Identity`'s name, in the policy namespace.
    identity: str

    def identity_subject(self) -> PolicyBindingSpecForProviderSubject:
        return PolicyBindingSpecForProviderSubject(
            identity=PolicyBindingSpecForProviderSubjectIdentity(name=self.identity)
        )
