"""Start an exact Environment Runtime with authenticated History ingress and Environments control."""

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from dataclasses import replace
from pathlib import Path

from agentplane.controlplane.environments.testing.environment_service_process import EnvironmentServiceProcess
from agentplane.controlplane.environments.testing.environmentcluster.kubernetes import EnvironmentCluster
from agentplane.controlplane.session_dispatcher.client import EnvironmentControlClient
from agentplane.env import config_pb2
from agentplane.env.e2e.testing.config import RunnerTestConfig
from agentplane.env.e2e.testing.gateway import Gateway
from agentplane.env.e2e.testing.history_ingress import history_ingress
from agentplane.env.e2e.testing.process import RunningRunner
from agentplane.history_service.testing.go_service import GoHistoryService, go_history_service
from agentplane.net.peertls import config_pb2 as peertls_config_pb2  # collides with this module's config_pb2
from agentplane.net.peertls.config import ENVIRONMENT_CONTROLLER_URI
from agentplane.policy.testing.policy_controller_process import PolicyController
from agentplane.testing.kubernetes_apiserver import KubernetesApiServer


@asynccontextmanager
async def run_runtime_with_history(
    config: RunnerTestConfig,
    runner_gateway: Gateway,
    history_service: GoHistoryService,
    environment: EnvironmentCluster,
    environment_service: EnvironmentServiceProcess,
    environment_control: EnvironmentControlClient,
    *,
    api: KubernetesApiServer,
    policy_controller: PolicyController,
    directory: Path,
) -> AsyncIterator[RunningRunner]:

    # The generated protocol stubs' own stub chain, which the mypy aspect resolves for direct deps only.
    # gazelle:include_dep @pypi//protobuf
    control = config_pb2.EnvironmentRuntimeControl(
        listen_address="127.0.0.1:9090",
        security=peertls_config_pb2.Security(
            mtls=environment_service.issue_workload_tls(
                environment.environment_runtime_identity_uri, directory / "environment-runtime-transport"
            )
        ),
    )
    launched = replace(config, launch=replace(config.launch, environment_identity=environment.identity))
    # The second History replica verifies the Runtime's Environment Identity against the test API server.
    # Component readers and scripted writers keep using the original replica on the same database.
    ingress_directory = directory / "runner-history"
    ingress_directory.mkdir()
    async with (
        go_history_service(
            history_service.database_url,
            api=api,
            directory=ingress_directory,
            policy_controller=policy_controller,
            policy_controllers=history_service.policy_controllers,
            writer_namespaces=(environment.namespace,),
            svid_ca=environment_service.ca,
        ) as ingress_service,
        history_ingress(ingress_service.ingress_target) as ingress,
        RunningRunner(
            launched,
            runner_gateway,
            history=history_service.reader,
            control_endpoint=control,
            ingress_endpoint=ingress,
            observe_control=False,
            controller_credentials=environment_service.channel_credentials(ENVIRONMENT_CONTROLLER_URI),
            incarnation_uid=environment.pod_uid,
            on_bound=lambda: environment_service.wait_for_runner(environment_control, environment),
        ) as started,
    ):
        yield started
