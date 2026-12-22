"""One test's namespace on a real Kubernetes API server, its Sandboxes as an Environments database records them, and
the objects a Sandbox's readers find in it.

No controller, scheduler or kubelet runs: a Sandbox's or Pod's status is what the test writes, and nothing is
garbage-collected. Without its namespace controller the API server never finishes deleting a namespace, so each test
takes one of its own and leaves it with the control plane.
"""

from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path
from typing import Any
from uuid import uuid4

from kubernetes_asyncio import client as k8s_client

from agentplane import sandbox_resource
from agentplane.controlplane.environments.testing.sandbox_records import SandboxRecords
from agentplane.sandbox_resource import OperatingMode
from agentplane.subjects import ServiceAccountRef
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer

TEMPLATE = "test-runner-template"
RUNNER_IMAGE = "registry.test/runner:test"

READY: list[dict[str, Any]] = [
    {
        "type": "Ready",
        "status": "True",
        "reason": "WorkloadReady",
        "message": "",
        "lastTransitionTime": "2026-01-01T00:00:00Z",
    }
]
"""The conditions of a Sandbox whose controller reports its incarnation able to take work."""


@dataclass(frozen=True)
class SandboxNamespace:
    name: str
    # Where the namespace's Sandboxes are recorded, which its EnvironmentServices read.
    records: SandboxRecords
    core_v1: k8s_client.CoreV1Api
    # How another process reaches the same API server.
    kubeconfig: Path

    @classmethod
    async def new(cls, server: KubernetesApiServer, records: SandboxRecords) -> SandboxNamespace:
        """A namespace of the test's own, whose Sandboxes `records` keeps."""
        core_v1 = k8s_client.CoreV1Api(server.api)
        name = f"test-{uuid4().hex[:12]}"
        await core_v1.create_namespace(k8s_client.V1Namespace(metadata=k8s_client.V1ObjectMeta(name=name)))
        return cls(name=name, records=records, core_v1=core_v1, kubeconfig=server.kubeconfig)

    def account(self, name: str) -> ServiceAccountRef:
        """The ServiceAccount of this name here, which a Sandbox of the name runs as."""
        return ServiceAccountRef(namespace=self.name, name=name)

    async def patch_sandbox_spec(
        self, name: str, spec: dict[str, Any], *, identity_uid: str | None = None
    ) -> dict[str, Any]:
        """A merge patch of the Sandbox's spec, as its requester writes it; `None` removes a field."""
        return await self.records.patch_spec(self.name, name, spec, identity_uid=identity_uid)

    async def patch_sandbox_status(self, name: str, status: dict[str, Any]) -> dict[str, Any]:
        """A merge patch of the Sandbox's status, as its controller writes it; `None` removes a field."""
        return await self.records.patch_status(self.name, name, status)

    async def sandbox(
        self,
        name: str,
        *,
        identity: str,
        identity_uid: str,
        running: bool = True,
        conditions: list[dict[str, Any]] | None = None,
    ) -> dict[str, Any]:
        """A Sandbox of `TEMPLATE` naming `identity`, with the mode and conditions its controller reported. Running,
        its incarnation is the Pod of its name -- so a test creates that Pod first -- or, with no such Pod, one that
        is gone."""
        await self.records.create(
            self.name,
            name,
            {"template": TEMPLATE, "running": running, "identity": {"name": identity}},
            identity_uid=identity_uid,
        )
        status: dict[str, Any] = {
            "operatingMode": (OperatingMode.RUNNING if running else OperatingMode.SUSPENDED).value
        }
        if running:
            status["incarnation"] = {"name": name, "uid": await self._pod_uid(name)}
        if conditions is not None:
            status["conditions"] = conditions
        return await self.patch_sandbox_status(name, status)

    async def _pod_uid(self, name: str) -> str:
        try:
            pod = await self.core_v1.read_namespaced_pod(name, self.name)
        except k8s_client.ApiException as error:
            if error.status != 404:
                raise
            return str(uuid4())
        return str(pod.metadata.uid)

    async def runner(self, name: str, *, identity: str, identity_uid: str) -> tuple[dict[str, Any], k8s_client.V1Pod]:
        """A Ready Sandbox naming `identity` and the running, ready Pod labelled as its, as its controller leaves
        them. The Pod runs as the Sandbox's ServiceAccount."""
        owner = await self.records.create(
            self.name,
            name,
            {"template": TEMPLATE, "running": True, "identity": {"name": identity}},
            identity_uid=identity_uid,
        )
        await self.core_v1.create_namespaced_pod(
            self.name,
            k8s_client.V1Pod(
                metadata=k8s_client.V1ObjectMeta(
                    name=name,
                    labels={
                        sandbox_resource.SANDBOX_LABEL: name,
                        sandbox_resource.SANDBOX_UID_LABEL: owner["metadata"]["uid"],
                    },
                ),
                spec=k8s_client.V1PodSpec(
                    containers=[k8s_client.V1Container(name="environment-runtime", image=RUNNER_IMAGE)],
                    node_name="test-node",
                    service_account_name=name,
                ),
            ),
        )
        running = await self.core_v1.patch_namespaced_pod_status(
            name,
            self.name,
            {
                "status": {
                    "phase": "Running",
                    "podIP": "127.0.0.1",
                    "conditions": [{"type": "Ready", "status": "True"}],
                    "containerStatuses": [
                        {
                            "name": "environment-runtime",
                            "image": RUNNER_IMAGE,
                            "imageID": "",
                            "ready": True,
                            "restartCount": 0,
                            "state": {"running": {}},
                        }
                    ],
                }
            },
        )
        raw = await self.patch_sandbox_status(
            name,
            {
                "operatingMode": OperatingMode.RUNNING.value,
                "incarnation": {"name": name, "uid": running.metadata.uid},
                "conditions": READY,
            },
        )
        return raw, running
