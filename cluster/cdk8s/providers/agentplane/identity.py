"""Ergonomic wrapper for the Agentplane Crossplane provider's `Identity` kind
(cluster/providers/agentplane), following cdk8s-plus's own construction pattern: a class named after the kind.

The provider declares the record through PolicyService, which owns it. It has no ProviderConfig: it
authenticates with its own service SVID (see crossplane_provider_agentplane.py).
"""

from __future__ import annotations

from agentplane_m_identity_crds.works.allegedly.m.agentplane import (
    Identity as _Identity,
    IdentitySpec,
    IdentitySpecForProvider,
)
from agentplane_m_policybinding_crds.works.allegedly.m.agentplane import (
    PolicyBindingSpecForProviderSubject,
    PolicyBindingSpecForProviderSubjectIdentity,
)
from cdk8s import ApiObjectMetadata
from constructs import Construct


class Identity(_Identity):
    """Who an agent is, a policy subject and nothing else."""

    def __init__(self, scope: Construct, id: str, *, metadata: ApiObjectMetadata, description: str) -> None:
        super().__init__(
            scope,
            id,
            metadata=metadata,
            spec=IdentitySpec(for_provider=IdentitySpecForProvider(description=description)),
        )

    def binding_subject(self) -> PolicyBindingSpecForProviderSubject:
        """This Identity as a `PolicyBinding`'s subject, which the binding's namespace must be."""
        return PolicyBindingSpecForProviderSubject(identity=PolicyBindingSpecForProviderSubjectIdentity(name=self.name))
