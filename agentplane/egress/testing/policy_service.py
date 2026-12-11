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
from pathlib import Path

from agentplane.environments.testing.environment_service_endpoint import environment_service_endpoint
from agentplane.environments.testing.environment_service_process import run_environment_service
from agentplane.environments.testing.sandbox_records import SandboxRecords
from agentplane.net.peertls.config import EGRESS_PROXY_URI, SANDBOX_CONTROLLER_URI
from agentplane.policy_controller.testing.policy_controller_process import (
    LAUNCHED_SERVICE_URIS,
    PolicyController,
    policy_controller,
)
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from testing.postgres import DatabaseNames, create_temporary_database
from util.db_url import render_postgresql_url


@asynccontextmanager
async def egress_policy_controller(
    api: KubernetesApiServer,
    namespace: str,
    directory: Path,
    *,
    workload_namespace: str,
    postgres_admin_url: str,
    database_names: DatabaseNames,
) -> AsyncIterator[PolicyController]:
    """A Policy Controller over `api`'s `namespace`, with its own temporary database, issuing workload registrations
    in `workload_namespace`.

    It creates `namespace`. `directory` is created here and holds its certificates and config. The egress proxy
    reads it as `EGRESS_PROXY_URI`. Its Sandbox checks read the EnvironmentService of `workload_namespace`, over the
    rows of its `sandbox_records`.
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
                database_url=render_postgresql_url(url, "postgresql", query={"sslmode": "disable"}),
                workload_issuer="test-workload-issuer",
                workload_namespaces={workload_namespace},
                workload_reader_namespaces={EGRESS_PROXY_URI: {workload_namespace}},
                environments=(endpoint.policy_controller_peer(), SandboxRecords(environments_url)),
            ) as service,
            run_environment_service(
                api.kubeconfig,
                service,
                caller_uri=SANDBOX_CONTROLLER_URI,
                endpoint=endpoint,
                runtime_proxy=False,
                sandbox_namespace=workload_namespace,
            ),
        ):
            yield service
