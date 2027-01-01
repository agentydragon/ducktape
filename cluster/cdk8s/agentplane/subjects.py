"""A Kubernetes ServiceAccount reference, defined once for every service that names one.

A ServiceAccount is the account a Pod runs as: what the Kubernetes API server authorizes and what
platform callers authenticate as. Agentplane policy bindings name Identities, never a ServiceAccount.
"""

from __future__ import annotations

from pydantic import BaseModel, ConfigDict, Field


class ServiceAccountRef(BaseModel):
    """One ServiceAccount, by namespace and name."""

    model_config = ConfigDict(extra="forbid", populate_by_name=True, frozen=True)

    namespace: str = Field(min_length=1)
    name: str = Field(min_length=1)
