"""The PostgreSQL Policy Controller the egress proxy reads Identities, rules and grants from.

The proxy reads Identities and workload registrations through PolicyService, so its tests run the real PostgreSQL-backed controller (the
Component tier, docs/test_tiers.md). A test creates Identities through
`PolicyController.create_identity` and supplies policy through the manager. The controller authenticates to
Kubernetes with the admin kubeconfig, so cutting one proxy replica's Kubernetes access leaves its PolicyService
views current.
"""

from __future__ import annotations

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import replace
from pathlib import Path

from agentplane.controlplane.environments.testing.environment_service_endpoint import environment_service_endpoint
from agentplane.controlplane.environments.testing.environment_service_process import controller_service
from agentplane.net.peertls.config import EGRESS_PROXY_URI
from agentplane.policy.testing.policy_controller_process import (
    LAUNCHED_SERVICE_URIS,
    PolicyController,
    policy_controller,
)
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from agentplane.testing.postgres_url import go_postgres_url
from testing.postgres import DatabaseNames, create_temporary_database


@asynccontextmanager
async def egress_policy_controller(
    api: KubernetesApiServer,
    namespace: str,
    directory: Path,
    *,
    workload_namespace: str,
    reconcile: bool = True,
    postgres_admin_url: str,
    database_names: DatabaseNames,
) -> AsyncIterator[PolicyController]:
    """A Policy Controller over `api`'s `namespace`, with its own temporary database, issuing workload registrations
    in `workload_namespace`.

    It creates `namespace`. `directory` is created here and holds its certificates and config. The egress proxy
    reads it as `EGRESS_PROXY_URI`. Its Environment checks read the EnvironmentService of `workload_namespace`, which runs the Environment Controller.
    """
    with (
        create_temporary_database(postgres_admin_url, database_names()) as url,
        create_temporary_database(postgres_admin_url, database_names()) as environments_url,
        environment_service_endpoint() as endpoint,
    ):
        async with (
            policy_controller(
                api.kubeconfig,
                policy_namespace=namespace,
                directory=directory / f"policy-controller-{namespace}",
                client_uris=LAUNCHED_SERVICE_URIS,
                database_url=go_postgres_url(url),
                workload_issuer="test-workload-issuer",
                workload_namespaces={workload_namespace},
                workload_reader_namespaces={EGRESS_PROXY_URI: {workload_namespace}},
                environments=(endpoint, environments_url),
            ) as service,
            controller_service(
                api.kubeconfig, service, endpoint, reconcile=reconcile, namespace=workload_namespace
            ) as environments,
        ):
            yield replace(service, environments=environments)
