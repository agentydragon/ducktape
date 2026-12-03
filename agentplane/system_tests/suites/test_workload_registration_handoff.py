"""A running Session across an isolated PolicyService registration database handoff."""

import base64
import hashlib
import json
from collections.abc import AsyncIterator
from contextlib import AsyncExitStack, asynccontextmanager
from pathlib import Path
from typing import Any

import pytest
import pytest_bazel
import yaml
from python.runfiles import Runfiles
from tenacity import AsyncRetrying, retry_if_exception_type, stop_after_delay, wait_fixed

from agentplane.crd_group import GROUP
from agentplane.system_tests.deployment.pytest_plugin import load_stack_inputs
from agentplane.system_tests.deployment.stack import StackInputs
from agentplane.system_tests.driver.cleanup_diagnostics import cleanup_without_masking
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.native_platform import native_platform_clients
from agentplane.system_tests.driver.native_sandbox import native_sandbox_scope
from agentplane.system_tests.driver.sandbox import ENVIRONMENT_RUNTIME_CONTAINER
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios.workload_session import live_workload_session

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
pytest_plugins = ("agentplane.system_tests.deployment.pytest_plugin",)

_TLS_MOUNT = "/run/agentplane/environment-runtime-tls"
_FENCE = "agentplane-workload-registration-fence"
_FENCE_MESSAGE = "Native workload registrations are frozen for the authority handoff."
_FENCE_PROBE_ROLE = "registration-handoff-fence-probe"


@pytest.fixture(scope="session")
def stack_inputs(runfiles: Runfiles, k3s_binary: Path) -> StackInputs:
    inputs = load_stack_inputs(runfiles, k3s_binary)
    readers = ["spiffe://agentplane/egress-proxy", "spiffe://agentplane/llm-ingress"]
    for name, filename, patch in (
        ("policy-controller-settings", "config.yaml", {"workload_reader_services": readers}),
        ("egress-go-settings", "settings.yaml", {"resolve_workloads_via_policy_service": True}),
        ("llm-ingress-settings", "settings.yaml", {"resolve_workloads_via_policy_service": True}),
    ):
        (config,) = (
            item
            for item in inputs.fixture.objects
            if item["kind"] == "ConfigMap"
            and item["metadata"].get("namespace") == inputs.fixture.namespace
            and item["metadata"]["name"] == name
        )
        settings = yaml.safe_load(config["data"][filename])
        config["data"][filename] = yaml.safe_dump(settings | patch)
    return inputs


@asynccontextmanager
async def _registration_write_fence(cluster: Cluster, sandbox_name: str) -> AsyncIterator[None]:
    api_version = "admissionregistration.k8s.io/v1"
    metadata = {"name": _FENCE}

    async def remove() -> None:
        await cluster.kubectl(
            "delete", f"rolebinding/{_FENCE_PROBE_ROLE}", f"role/{_FENCE_PROBE_ROLE}", "--ignore-not-found"
        )
        await cluster.kubectl(
            "delete",
            f"validatingadmissionpolicybinding/{_FENCE}",
            f"validatingadmissionpolicy/{_FENCE}",
            "--ignore-not-found",
        )

    try:
        await cluster.kubectl(
            "create",
            "-f",
            "-",
            body={
                "apiVersion": "v1",
                "kind": "List",
                "items": [
                    {
                        "apiVersion": api_version,
                        "kind": "ValidatingAdmissionPolicy",
                        "metadata": metadata,
                        "spec": {
                            "failurePolicy": "Fail",
                            "matchConstraints": {
                                "resourceRules": [
                                    {
                                        "apiGroups": [GROUP],
                                        "apiVersions": ["*"],
                                        "operations": ["CREATE", "UPDATE", "DELETE"],
                                        "resources": ["workloadcredentials", "workloadcredentials/*"],
                                        "scope": "Namespaced",
                                    }
                                ]
                            },
                            "matchConditions": [
                                {
                                    "name": "registration-namespace",
                                    "expression": f"request.namespace in {json.dumps([cluster.namespace])}",
                                }
                            ],
                            "validations": [{"expression": "false", "message": _FENCE_MESSAGE}],
                        },
                    },
                    {
                        "apiVersion": api_version,
                        "kind": "ValidatingAdmissionPolicyBinding",
                        "metadata": metadata,
                        "spec": {"policyName": _FENCE, "validationActions": ["Deny"]},
                    },
                ],
            },
        )

        async for attempt in AsyncRetrying(
            stop=stop_after_delay(30), wait=wait_fixed(1), retry=retry_if_exception_type(AssertionError), reraise=True
        ):
            with attempt:
                try:
                    await cluster.kubectl(
                        "annotate",
                        "workloadcredential",
                        sandbox_name,
                        "systest.agentplane.allegedly.works/fence=probe",
                        "--dry-run=server",
                    )
                except RuntimeError as error:
                    if _FENCE_MESSAGE not in str(error):
                        raise
                else:
                    raise AssertionError("the native registration fence is not active")

        # Kubernetes authorizes the import process's dry-run patch before evaluating the
        # admission fence. Only this fixture's already-fenced probe record needs patch RBAC.
        registration_resource = f"workloadcredentials.{GROUP}"
        await cluster.kubectl(
            "create",
            "role",
            _FENCE_PROBE_ROLE,
            "--verb=patch",
            f"--resource={registration_resource}",
            f"--resource-name={sandbox_name}",
        )
        account = f"{cluster.namespace}:policy-controller"
        await cluster.kubectl(
            "create", "rolebinding", _FENCE_PROBE_ROLE, f"--role={_FENCE_PROBE_ROLE}", f"--serviceaccount={account}"
        )
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(20), wait=wait_fixed(1), retry=retry_if_exception_type(RuntimeError), reraise=True
        ):
            with attempt:
                await cluster.kubectl(
                    "auth",
                    "can-i",
                    "patch",
                    f"{registration_resource}/{sandbox_name}",
                    f"--as=system:serviceaccount:{account}",
                )
        yield
    except BaseException as error:
        await cleanup_without_masking(error, remove)
        raise
    else:
        await remove()


async def _handoff_workload_registration(cluster: Cluster, sandbox_name: str) -> None:
    output = await cluster.exec(
        "deployment/policy-controller",
        "/usr/local/bin/policy-controller",
        "--fixture-import-workload-registrations",
        cluster.namespace,
        sandbox_name,
    )
    assert output == "postgres epoch=2"


async def _secret_certificate(cluster: Cluster, secret_name: str) -> tuple[str, bytes]:
    output = await cluster.kubectl(
        "get", "secret", secret_name, "-o", r'jsonpath={.metadata.uid}{"\n"}{.data.tls\.crt}'
    )
    uid, certificate = output.splitlines()
    return uid, base64.b64decode(certificate)


async def _renew_in_place(cluster: Cluster, pod_name: str, secret_name: str) -> bytes:
    async def read_certificate() -> dict[str, Any]:
        certificate = json.loads(await cluster.kubectl("get", "certificate.cert-manager.io", secret_name, "-o", "json"))
        assert isinstance(certificate, dict)
        return certificate

    secret_uid, old_leaf = await _secret_certificate(cluster, secret_name)
    original = await read_certificate()
    conditions = [condition for condition in original["status"]["conditions"] if condition["type"] != "Issuing"]
    # Use the same status trigger as cmctl renew so cert-manager reissues into the running Pod's
    # existing Secret without a deletion or a change to the requested identity.
    await cluster.kubectl(
        "patch",
        "certificate.cert-manager.io",
        secret_name,
        "--subresource=status",
        "--type=merge",
        "-p",
        json.dumps(
            {
                "metadata": {"resourceVersion": original["metadata"]["resourceVersion"]},
                "status": {
                    "conditions": [
                        *conditions,
                        {
                            "type": "Issuing",
                            "status": "True",
                            "reason": "ManuallyTriggered",
                            "message": "Certificate re-issuance manually triggered",
                            "observedGeneration": original["metadata"]["generation"],
                        },
                    ]
                },
            }
        ),
    )

    async for attempt in AsyncRetrying(
        stop=stop_after_delay(120), wait=wait_fixed(1), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            current = await read_certificate()
            assert current["metadata"]["uid"] == original["metadata"]["uid"]
            assert current["status"]["revision"] > original["status"]["revision"]
            uid, leaf = await _secret_certificate(cluster, secret_name)
            assert uid == secret_uid
            assert leaf != old_leaf

    expected = hashlib.sha256(leaf).hexdigest()
    cert_file = f"{_TLS_MOUNT}/tls.crt"
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(120), wait=wait_fixed(1), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            mounted = await cluster.exec(pod_name, "sha256sum", cert_file, container=ENVIRONMENT_RUNTIME_CONTAINER)
            assert mounted.split()[0] == expected
    return leaf


async def _fresh_egress_connect(cluster: Cluster, pod_name: str, leaf: bytes) -> None:
    certificate = f"{_TLS_MOUNT}/tls.crt"
    mounted = await cluster.exec(pod_name, "sha256sum", certificate, container=ENVIRONMENT_RUNTIME_CONTAINER)
    assert mounted.split()[0] == hashlib.sha256(leaf).hexdigest()
    proxy_ip = await cluster.kubectl("get", "service", "egress", "-o", "jsonpath={.spec.clusterIP}")
    proxy_name = f"egress-admin.{cluster.namespace}.svc.cluster.local"
    destination = f"llm-ingress.{cluster.namespace}.svc.cluster.local:8080"
    # The fixture proxy certificate names egress-admin. Dial the forward listener on the
    # proxy Service with that DNS name and the original Pod's mounted workload certificate.
    status = await cluster.exec(
        pod_name,
        "curl",
        "--silent",
        "--show-error",
        "--max-time",
        "10",
        "--http1.1",
        "--noproxy",
        proxy_name,
        "--resolve",
        f"{proxy_name}:8888:{proxy_ip}",
        "--cacert",
        f"{_TLS_MOUNT}/workload-ca.crt",
        "--cert",
        certificate,
        "--key",
        f"{_TLS_MOUNT}/tls.key",
        "--head",
        "--request",
        "CONNECT",
        "--request-target",
        destination,
        "--header",
        f"Host: {destination}",
        "--output",
        "/dev/null",
        "--write-out",
        "%{http_code}",
        f"https://{proxy_name}:8888/",
        container=ENVIRONMENT_RUNTIME_CONTAINER,
    )
    assert status == "200"


@pytest.mark.scripted_model
async def test_completed_turns_across_registration_handoff(cluster: Cluster, scripted: ScriptedUpstream) -> None:
    # The native Sandbox writer cleans up the Pod. The copied registration still references
    # its Identity in PostgreSQL, so the cold fixture disposes of both at stack teardown.
    async with (
        native_platform_clients(cluster) as platform,
        native_sandbox_scope(cluster, platform, retain_identities=True) as create,
        AsyncExitStack() as fence_scope,
        live_workload_session(cluster, platform, create, scripted, sandbox_prefix="systest-registration") as (
            sandbox_name,
            next_turn,
        ),
    ):
        registration = json.loads(await cluster.kubectl("get", "workloadcredential", sandbox_name, "-o", "json"))
        pod_name = registration["spec"]["pod"]["name"]
        secret_name = registration["status"]["secretName"]
        original_credential = await _secret_certificate(cluster, secret_name)
        await fence_scope.enter_async_context(_registration_write_fence(cluster, sandbox_name))
        await _handoff_workload_registration(cluster, sandbox_name)
        assert await _secret_certificate(cluster, secret_name) == original_credential
        await _fresh_egress_connect(cluster, pod_name, original_credential[1])
        await next_turn("after-registration-handoff", "Read the marker after the registration database handoff.")
        renewed = await _renew_in_place(cluster, pod_name, secret_name)
        await _fresh_egress_connect(cluster, pod_name, renewed)
        await next_turn("after-certificate-renewal", "Read the marker after the workload certificate renews.")


if __name__ == "__main__":
    pytest_bazel.main()
