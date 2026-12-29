"""The subject an Agentplane policy binds to, defined once for every service that binds one.

A subject is a Kubernetes ServiceAccount: the one a workload's Pod runs as, which is what the
egress proxy authenticates it by and what the Kubernetes API server authorizes. The Action Service
admits Identities only: a ServiceAccount subject admits no caller there. This model is the Python
representation of a ServiceAccount `Subject` in the Crossplane provider's `PolicyBinding`
(`cluster/providers/agentplane/apis/v1alpha1/policy_rule_types.go`).

ServiceAccount subjects remain useful for platform workloads and external callers. Environment workload
permissions are attached to its named `Identity` instead of an Environment-owned ServiceAccount.
"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field


class ServiceAccountRef(BaseModel):
    """One ServiceAccount, by namespace and name.

    Namespaced because a subject is not always in the namespace enforcing it: an agent this cluster
    does not host runs where it runs, and naming its namespace is how a binding reaches it.
    """

    model_config = ConfigDict(extra="forbid", populate_by_name=True, frozen=True)

    namespace: str = Field(min_length=1)
    name: str = Field(min_length=1)
