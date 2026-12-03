"""Central inference remains available while Egress decision history is unavailable."""

from __future__ import annotations

import asyncio
import json
from datetime import UTC, datetime
from uuid import uuid4

import pytest
import pytest_bazel
from tenacity import AsyncRetrying, retry_if_result, stop_after_delay, wait_fixed

from agentplane.app.testing.client import Client
from agentplane.egress.api.admin.egress_admin_pb2 import Decision
from agentplane.net.peertls.config import EGRESS_PROXY_URI
from agentplane.proto import event_pb2, session_pb2
from agentplane.session_dispatcher.dispatcher.testing_client import SessionDispatcherClient
from agentplane.system_tests.driver.agent import Agent
from agentplane.system_tests.driver.central_sampler import MODEL, central_stack
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.sandbox import POD_TEMPLATE, Sandboxes
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios import egress_platform
from agentplane.system_tests.scenarios.session import (
    create_exact_codex_session,
    submit_exact_input,
    wait_for_setup,
    wait_for_turn_status,
)
from agentplane.testing.codex_model import CodexModel
from agentplane.testing.scripted_model import Text

# gazelle:include_dep @pypi//protobuf

pytest_plugins = ("agentplane.system_tests.deployment.pytest_plugin", "agentplane.system_tests.app_fixtures")


async def _complete_turn(agent: Agent, model: CodexModel, prompt: str, answer: str) -> None:
    turn = asyncio.create_task(agent.run(prompt))
    request = await asyncio.wait_for(model.request(), timeout=30)
    await model.reply(request, Text(answer))
    result = await turn
    assert result.status == event_pb2.TURN_STATUS_COMPLETED


async def _health_probe(cluster: Cluster, service: str | None) -> bool:
    command = [
        "/healthprobe",
        "--target",
        "127.0.0.1:8081",
        "--ca-file",
        "/etc/agentplane-egress/svid-ca/ca-certificates.crt",
        "--server-uri",
        EGRESS_PROXY_URI,
    ]
    if service is not None:
        command.extend(("--service", service))
    try:
        await cluster.exec("deployment/egress", *command, timeout_s=10)
    except RuntimeError:
        return False
    return True


async def _endpoint_addresses(cluster: Cluster, service: str) -> set[str]:
    endpoints = json.loads(await cluster.kubectl("get", "endpoints", service, "-o", "json"))
    return {address["ip"] for subset in endpoints.get("subsets", []) for address in subset.get("addresses", [])}


async def _wait_egress_database_stopped(cluster: Cluster) -> None:
    async with asyncio.timeout(120):
        while True:
            pods = json.loads(
                await cluster.kubectl(
                    "get",
                    "pods",
                    "-l",
                    "app.kubernetes.io/name=postgres,app.kubernetes.io/instance=postgres-egress",
                    "-o",
                    "json",
                )
            )["items"]
            if not pods:
                return
            await asyncio.sleep(0.25)


async def _ordinary_egress_result(cluster: Cluster, pod: str, url: str) -> str:
    """Return the exact status and correlated Egress admission header from a Sandbox sidecar request."""
    return await cluster.exec(
        pod,
        "/bin/bash",
        "-c",
        """response=$("$0" "$@" 2>&1)
status=$?
printf '%s\\n' "$response"
printf 'curl-exit: %s\\n' "$status"
exit 0
""",
        "curl",
        "--silent",
        "--show-error",
        "--noproxy",
        "",
        "--proxy",
        "http://127.0.0.1:3128",
        "--output",
        "/dev/null",
        "--dump-header",
        "-",
        "--write-out",
        "\\ncurl-status: %{http_code}\\n",
        "--max-time",
        "15",
        url,
        container="environment-runtime",
    )


async def _wait_endpoint_state(cluster: Cluster, service: str, *, available: bool) -> set[str]:
    async with asyncio.timeout(120):
        while True:
            addresses = await _endpoint_addresses(cluster, service)
            if bool(addresses) is available:
                return addresses
            await asyncio.sleep(0.25)


async def _wait_health(cluster: Cluster, service: str | None, *, serving: bool) -> None:
    async def probe() -> bool:
        return await _health_probe(cluster, service)

    await AsyncRetrying(
        stop=stop_after_delay(60),
        wait=wait_fixed(0.25),
        retry=retry_if_result(lambda actual: actual is not serving),
        reraise=True,
    )(probe)


@pytest.mark.scripted_model
@pytest.mark.timeout(900)
async def test_hosted_codex_and_delegated_sampler_use_old_and_new_routes_during_history_outage(
    cluster: Cluster,
    client: Client,
    dispatcher: SessionDispatcherClient,
    sandbox: Sandboxes,
    scripted: ScriptedUpstream,
) -> None:
    """Prove an old hosted client and a new direct sampler route behave independently.

    The fixture owns both ingress deployments. Its Egress PostgreSQL has a separate disposable
    Deployment so taking the decision store down cannot disturb PolicyService, History or Sampler.
    """
    view = await sandbox("systest-inference-old-client")
    assert view.kubernetes_diagnostics.HasField("pod")
    model = scripted.model(view.kubernetes_diagnostics.pod.name, session_pb2.HARNESS_CODEX)
    assert isinstance(model, CodexModel)
    agent = await Agent.create(
        client,
        dispatcher,
        sandbox=view.target.name,
        sandbox_uid=view.target.uid,
        identity_name=view.identity_name,
        harness=session_pb2.HARNESS_CODEX,
        model=MODEL,
    )

    old_service = "llm-ingress"
    old_host = f"{old_service}.{cluster.namespace}.svc.cluster.local"
    old_addresses = await _wait_endpoint_state(cluster, old_service, available=True)
    await _wait_endpoint_state(cluster, "egress-inference", available=True)
    service = json.loads(await cluster.kubectl("get", "service", "egress-inference", "-o", "json"))
    assert service["spec"]["selector"]["agentplane.allegedly.works/inference"] == "enabled"
    assert await _health_probe(cluster, None)
    assert await _health_probe(cluster, "inference")

    # This complete provider call comes from the hosted Sandbox through its existing llm-ingress
    # address and the Egress CONNECT path. The recorded allow decision is the baseline before the
    # isolated History outage.
    admitted_after = datetime.now(UTC)
    await _complete_turn(agent, model, "Complete one hosted Codex turn through the current ingress.", "old route ok")
    admitted = await egress_platform.decision_for(
        cluster,
        await client.get_environment(view.target),
        old_host,
        reader_svid_secret="app-workload-tls",
        after=admitted_after,
    )
    assert admitted.outcome == Decision.OUTCOME_ALLOW, admitted
    assert admitted.method == "CONNECT", admitted

    # Exercise the exact later diagnostic while the route is healthy. The runner sidecar uses its
    # mounted workload CA and SVID for the HTTPS service hop; curl sends ordinary HTTP through that
    # sidecar so the probe does not disable TLS verification. The fixture upstream returns 404 for
    # this unimplemented metadata route, proving the request traversed both services successfully.
    probe_url = f"http://{old_host}:8080/v1/models"
    healthy_probe = await _ordinary_egress_result(cluster, view.kubernetes_diagnostics.pod.name, probe_url)
    assert "curl-exit: 0" in healthy_probe, healthy_probe
    assert "curl-status: 404" in healthy_probe, healthy_probe
    assert "x-agentplane-egress:" not in healthy_probe.lower(), healthy_probe

    # Keep an untouched Sandbox sidecar for the outage probe. The first sidecar may keep its
    # admitted CONNECT alive across the history outage, which would let requests through without a
    # new Egress admission. This fresh sidecar has the same workload policy and route but has not
    # opened the old ingress connection yet.
    outage_probe = await sandbox("systest-inference-fresh-egress-admission")
    assert outage_probe.kubernetes_diagnostics.HasField("pod")
    assert outage_probe.kubernetes_diagnostics.pod.uid != view.kubernetes_diagnostics.pod.uid

    # Prepare a real delegated Session before the outage. Its next model request is routed through
    # the new Service, with the same trusted sampler SVID and Session attribution.
    async with central_stack(cluster, template=POD_TEMPLATE) as deployed:
        session_id, command_id = str(uuid4()), str(uuid4())
        direct_model = scripted.session_model(session_id, session_pb2.HARNESS_CODEX)
        assert isinstance(direct_model, CodexModel)
        await create_exact_codex_session(
            deployed, session_id, cwd="/state/workspaces/inference-endpoint", setup_script=":\n"
        )
        await wait_for_setup(deployed, session_id)

        try:
            await cluster.kubectl("scale", "deployment/postgres-egress", "--replicas=0")
            await _wait_endpoint_state(cluster, "postgres-egress-primary", available=False)
            await _wait_egress_database_stopped(cluster)

            # Pod readiness stays on the embedded listener and Identity snapshot. The standard
            # health service still reports the Egress history dependency to operators. An actual
            # Sandbox CONNECT to the old ingress address fails closed before the provider sees it.
            await _wait_health(cluster, None, serving=False)
            await _wait_health(cluster, "inference", serving=True)
            await _wait_endpoint_state(cluster, "egress-inference", available=True)
            assert (
                json.loads(await cluster.kubectl("get", "deployment", "egress", "-o", "json"))["status"][
                    "readyReplicas"
                ]
                == 1
            )
            ordinary_egress = await _ordinary_egress_result(
                cluster, outage_probe.kubernetes_diagnostics.pod.name, probe_url
            )
            assert "curl-exit: 0" in ordinary_egress, ordinary_egress
            assert "curl-status: 502" in ordinary_egress, ordinary_egress
            assert "x-agentplane-egress: denied; reason=unavailable" in ordinary_egress.lower(), ordinary_egress

            submitted = await submit_exact_input(
                deployed,
                session_id,
                command_id=command_id,
                text="Complete one delegated sampler stream while Egress history is unavailable.",
            )
            assert submitted.dispatch.command_id == command_id
            request = await asyncio.wait_for(direct_model.request(), timeout=30)
            assert request.native.client_metadata.session_id == session_id
            await direct_model.reply(request, Text("The direct sampler route stayed available."))
            await wait_for_turn_status(deployed, session_id, command_id, event_pb2.TURN_STATUS_COMPLETED)

            # The old standalone endpoint remains addressable throughout the canary.
            assert await _endpoint_addresses(cluster, old_service) == old_addresses
        finally:
            # The fixture Postgres uses EmptyDir. Recreate that disposable Egress history DB, then
            # restart only this fixture's Egress Deployment so its embedded migration runs again.
            await cluster.kubectl("scale", "deployment/egress", "--replicas=0")
            await _wait_endpoint_state(cluster, "egress-inference", available=False)
            await cluster.kubectl("scale", "deployment/postgres-egress", "--replicas=1")
            await cluster.kubectl("rollout", "status", "deployment/postgres-egress", "--timeout=120s")
            await cluster.kubectl("scale", "deployment/egress", "--replicas=1")
            await cluster.kubectl("rollout", "status", "deployment/egress", "--timeout=180s")

        await _wait_health(cluster, None, serving=True)
        await _wait_health(cluster, "inference", serving=True)
        assert await _endpoint_addresses(cluster, old_service) == old_addresses
        await _wait_endpoint_state(cluster, "egress-inference", available=True)

    # An explicit next turn after recovery still uses the pre-migration hosted client's config.
    recovered_after = datetime.now(UTC)
    await _complete_turn(agent, model, "Complete a hosted Codex turn after history recovery.", "old route recovered")
    recovered = await egress_platform.decision_for(
        cluster,
        await client.get_environment(view.target),
        old_host,
        reader_svid_secret="app-workload-tls",
        after=recovered_after,
    )
    assert recovered.outcome == Decision.OUTCOME_ALLOW, recovered


if __name__ == "__main__":
    pytest_bazel.main()
