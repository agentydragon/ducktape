"""Explicit Kubernetes access for one deployment under test."""

import asyncio
import json
from collections.abc import AsyncIterator, Callable
from contextlib import asynccontextmanager
from dataclasses import dataclass
from pathlib import Path

from kubernetes_asyncio import client as k8s, config as k8s_config

# The longest `kubectl wait` a scenario asks for is 300 s; kubectl gets a little more to report it.
KUBECTL_SECONDS = 310


@dataclass(frozen=True)
class Cluster:
    kubeconfig: Path
    namespace: str
    kubectl_command: tuple[str, ...]

    def command(self, *args: str) -> tuple[str, ...]:
        return (*self.kubectl_command, "--kubeconfig", str(self.kubeconfig), "-n", self.namespace, *args)

    async def kubectl(
        self,
        *args: str,
        body: object | None = None,
        check_failure: Callable[[], None] | None = None,
        timeout_s: float = KUBECTL_SECONDS,
    ) -> str:
        process = await asyncio.create_subprocess_exec(
            *self.command(*args),
            stdin=asyncio.subprocess.PIPE if body is not None else None,
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
        )
        try:
            async with asyncio.timeout(timeout_s):
                async with asyncio.TaskGroup() as tasks:
                    output = tasks.create_task(
                        process.communicate(json.dumps(body).encode() if body is not None else None)
                    )
                    if check_failure is not None:
                        while not output.done():
                            check_failure()
                            await asyncio.wait([output], timeout=0.25)
                stdout, stderr = output.result()
        except BaseException:
            if process.returncode is None:
                process.kill()
            await process.wait()
            raise
        if process.returncode:
            raise RuntimeError(f"kubectl {' '.join(args)}: {stderr.decode()}")
        return stdout.decode().strip()

    async def service_target(self, service: str, port: int) -> str:
        """Use the stable Service IP through replica crashes and rollouts."""
        cluster_ip = await self.kubectl("get", "service", service, "-o", "jsonpath={.spec.clusterIP}")
        return f"{cluster_ip}:{port}"

    async def get_object(self, kind: str, name: str) -> dict:
        decoded = json.loads(await self.kubectl("get", kind, name, "-o", "json"))
        assert isinstance(decoded, dict)
        return decoded

    async def wait_for_rollout(self, deployment: str) -> None:
        await self.kubectl("rollout", "status", deployment, "--timeout=120s")

    async def exec(
        self, target: str, *argv: str, container: str | None = None, timeout_s: float = KUBECTL_SECONDS
    ) -> str:
        """Run a command in a pod selected by name or a kubectl resource reference."""
        container_args = ("-c", container) if container is not None else ()
        return await self.kubectl("exec", target, *container_args, "--", *argv, timeout_s=timeout_s)

    @asynccontextmanager
    async def api_client(self) -> AsyncIterator[k8s.ApiClient]:
        configuration = k8s.Configuration()
        await k8s_config.load_kube_config(config_file=str(self.kubeconfig), client_configuration=configuration)
        async with k8s.ApiClient(configuration) as api:
            yield api
