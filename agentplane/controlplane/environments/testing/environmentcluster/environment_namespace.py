"""A namespace with its own Environment Controller on envtest."""

from dataclasses import dataclass
from pathlib import Path
from uuid import uuid4

from kubernetes_asyncio import client as k8s_client

from agentplane.controlplane.environments.testing.controller_site import ControllerSite, controller_site
from agentplane.policy.testing.policy_controller_process import PolicyControllers
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer
from cluster.cdk8s.agentplane.subjects import ServiceAccountRef


@dataclass(frozen=True)
class EnvironmentNamespace:
    name: str
    site: ControllerSite
    core_v1: k8s_client.CoreV1Api
    # How another process reaches the same API server.
    kubeconfig: Path

    @classmethod
    async def new(cls, server: KubernetesApiServer, controllers: PolicyControllers) -> EnvironmentNamespace:
        """A namespace of the test's own, served by its controller."""
        core_v1 = k8s_client.CoreV1Api(server.api)
        name = f"test-{uuid4().hex[:12]}"
        await core_v1.create_namespace(k8s_client.V1Namespace(metadata=k8s_client.V1ObjectMeta(name=name)))
        policy = await controllers.serving(name, workload_registrations=True)
        return cls(name=name, site=await controller_site(server, policy), core_v1=core_v1, kubeconfig=server.kubeconfig)

    def account(self, name: str) -> ServiceAccountRef:
        """The ServiceAccount of this name here, which an Environment of the name runs as."""
        return ServiceAccountRef(namespace=self.name, name=name)
