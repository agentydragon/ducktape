"""The PostgreSQL Policy Controller the egress proxy reads Identities, rules and grants from.

The proxy reads Identities and workload registrations through PolicyService, so its tests run the real PostgreSQL-backed controller (the
Component tier, docs/test_tiers.md). A test creates Identities through
`PolicyController.create_identity` and supplies policy through the manager. The controller authenticates to
Kubernetes with the admin kubeconfig, so cutting one proxy replica's Kubernetes access leaves its PolicyService
views current.
"""

from __future__ import annotations

import asyncio
import os
from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from pathlib import Path

import yaml
from python.runfiles import Runfiles

from agentplane.net.peertls.config import EGRESS_PROXY_URI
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
    """A database-mode Policy Controller over `api`'s `namespace`, with its own temporary database.

    It creates `namespace`. `directory` is created here and holds its certificates and config. The egress proxy
    reads it as `EGRESS_PROXY_URI`.
    """
    # The Policy Controller watches Certificates in native workload namespaces. Tests supply the
    # registration state and use their own CA for the presenting workload SVIDs.
    path = Runfiles.CreateOrRaise().Rlocation(os.environ["CERT_MANAGER_CERTIFICATE_CRD"])
    assert path is not None
    definition = yaml.safe_load(await asyncio.to_thread(Path(path).read_text))
    await api.install_crds(definition)
    with create_temporary_database(postgres_admin_url, database_names()) as url:
        async with policy_controller(
            api.kubeconfig,
            policy_namespace=namespace,
            directory=directory / f"policy-controller-{namespace}",
            client_uris=LAUNCHED_SERVICE_URIS,
            database_url=render_postgresql_url(url, "postgresql", query={"sslmode": "disable"}),
            workload_issuer="test-workload-issuer",
            workload_namespaces={workload_namespace},
            workload_reader_namespaces={EGRESS_PROXY_URI: {workload_namespace}},
        ) as service:
            yield service
