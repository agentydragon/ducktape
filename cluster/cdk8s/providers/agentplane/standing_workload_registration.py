"""Ergonomic wrapper for the Agentplane Crossplane provider's `StandingWorkloadRegistration` kind
(cluster/providers/agentplane), following cdk8s-plus's own construction pattern: a class named after the kind.

The provider declares the registration through PolicyService, which owns it; the Policy Controller
issues its SVID into the Secret `svid-<name>` beside the declaration
(agentplane/docs/workload_authentication.md).
"""

from __future__ import annotations

from agentplane_m_standingworkloadregistration_crds.works.allegedly.m.agentplane import (
    StandingWorkloadRegistration as _StandingWorkloadRegistration,
    StandingWorkloadRegistrationSpec,
    StandingWorkloadRegistrationSpecForProvider,
    StandingWorkloadRegistrationSpecReferencePolicies,
    StandingWorkloadRegistrationSpecReferencePoliciesIdentity,
    StandingWorkloadRegistrationSpecReferencePoliciesIdentityResolve,
)
from cdk8s import ApiObjectMetadata
from constructs import Construct

from cluster.cdk8s.providers.agentplane.identity import Identity


class StandingWorkloadRegistration(_StandingWorkloadRegistration):
    """A standing workload's registration, acting as `subject`, an `Identity` of the policy namespace.

    Crossplane resolves the Git-managed Identity on each reconcile. PolicyService pins its UID.
    A different subject requires a new declaration and credential. The
    Flux annotation makes kustomize-controller do that (delete, then recreate) instead of failing the
    apply. Deleting the declaration revokes the registration and the new one has a new credential ID,
    so the workload's `svid-<name>` Secret is reissued and the workload rolls (Reloader) before it
    reaches the proxy again.
    """

    def __init__(self, scope: Construct, id: str, *, metadata: ApiObjectMetadata, subject: Identity) -> None:
        super().__init__(
            scope,
            id,
            metadata=metadata,
            spec=StandingWorkloadRegistrationSpec(
                for_provider=StandingWorkloadRegistrationSpecForProvider(identity_name=subject.name),
                reference_policies=StandingWorkloadRegistrationSpecReferencePolicies(
                    identity=StandingWorkloadRegistrationSpecReferencePoliciesIdentity(
                        resolve=StandingWorkloadRegistrationSpecReferencePoliciesIdentityResolve.ALWAYS
                    )
                ),
            ),
        )
        self.metadata.add_annotation("kustomize.toolkit.fluxcd.io/force", "enabled")
