"""App-free Pod Egress scenarios for workload credentials and Kubernetes identity."""

from __future__ import annotations

import asyncio
import contextlib
import json
import secrets
from datetime import UTC, datetime, timedelta
from typing import Any
from uuid import uuid4

from google.protobuf import json_format
from more_itertools import one
from tenacity import AsyncRetrying, stop_after_delay, wait_fixed

from agentplane.action_service.api.contracts import action_service_pb2
from agentplane.egress import sidecar_config
from agentplane.egress.api.admin.egress_admin_pb2 import Decision
from agentplane.egress.resources import placeholder_of
from agentplane.environments.v1 import environment_service_pb2
from agentplane.policy.v1 import policy_service_pb2
from agentplane.proto import identity_pb2
from agentplane.system_tests.deployment import svid_box
from agentplane.system_tests.driver.action_cli import CLI, submission
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.policy_objects import PolicyObjects
from agentplane.system_tests.driver.policy_service import actions_policy_client, policy_manager_client
from agentplane.system_tests.driver.sandbox import Sandboxes
from agentplane.system_tests.driver.tracing import tracer
from agentplane.system_tests.driver.workload_registrations import live_registration
from agentplane.system_tests.scenarios.egress_platform import (
    BINDING_SECONDS,
    KUBERNETES_HOST,
    UNLISTED_HOST,
    create_kubernetes_probe,
    decision_for,
    standing_account,
    wait_for_kubernetes_probe,
)
from cluster.cdk8s.agentplane.namespaces import kubernetes_accounts_namespace

# The runner container calls the Action Service as the Sandbox; the box alone mounts its SVID.
_SANDBOX_GROUP = "sandbox"
_BOX_CONTAINER = "sandbox"
_RUNNER_CONTAINER = "environment-runtime"
_BOX_SVID_DIR = "/run/agentplane/workload-svid"
_SIDECAR_PROXY = "http://127.0.0.1:3128"
_STANDING_SECONDS = 120.0


async def _whoami(cluster: Cluster, view: environment_service_pb2.EnvironmentDescriptor, credential: str) -> str:
    """The username the API server sees for a `kubectl auth whoami` the Sandbox sends through its proxy."""
    return await cluster.exec(
        view.kubernetes_diagnostics.pod.name,
        "kubectl",
        f"--server=https://{KUBERNETES_HOST}",
        f"--token={placeholder_of(credential)}",
        "auth",
        "whoami",
        "-o",
        "jsonpath={.status.userInfo.username}",
        container=_RUNNER_CONTAINER,
    )


async def _egress_refusal(cluster: Cluster, pod: str, url: str, *headers: str) -> str | None:
    """The proxy's refusal reason for `url` from `pod`'s workload container; None when it refused nothing."""
    response = await cluster.exec(
        pod,
        "/bin/bash",
        "-c",
        """response=$("$0" "$@")
status=$?
if [ "$status" -eq 56 ] && printf '%s\\n' "$response" | grep -Eiq '^[[:space:]]*X-Agentplane-Egress:'; then
  printf '%s\\n' "$response"
  exit 0
fi
printf '%s\\n' "$response"
exit "$status"
""",
        "curl",
        "--silent",
        # The destination's TLS is the proxy's interception, which this test does not check.
        "--insecure",
        "--proxy",
        _SIDECAR_PROXY,
        "--output",
        "/dev/null",
        "--dump-header",
        "-",
        "--max-time",
        "15",
        *(argument for header in headers for argument in ("--header", header)),
        url,
        container="workload",
    )
    for line in response.splitlines():
        name, _, value = line.partition(":")
        if name.strip().lower() == "x-agentplane-egress":
            reason = json.loads(value.strip())["reason"]
            if not isinstance(reason, str):
                raise ValueError("egress refusal reason must be a string")
            return reason
    return None


def _with_secret(volume: dict[str, Any], secret: str) -> dict[str, Any]:
    """The runner's projected TLS volume with the standing record's Secret as its Secret source. Its
    ConfigMap sources stay: the sidecar verifies the proxy against `workload-ca.crt`, which no SVID
    Secret carries."""
    projected = volume["projected"]
    sources = [
        {"secret": {**source["secret"], "name": secret}} if "secret" in source else source
        for source in projected["sources"]
    ]
    return {**volume, "projected": {**projected, "sources": sources}}


def _standing_pod_spec(runner: dict[str, Any], box_labels: dict[str, str], secret: str) -> dict[str, Any]:
    """The runner Pod's own egress sidecar, presenting the standing record's Secret in place of the
    incarnation's, beside an idle workload container. Nothing else of the runner is copied."""
    spec = runner["spec"]
    sidecar = next(c for c in spec["initContainers"] if c["name"] == sidecar_config.CONTAINER_NAME)
    mounted = {mount["name"] for mount in sidecar["volumeMounts"]}
    (tls_volume,) = (
        m["name"] for m in sidecar["volumeMounts"] if m["mountPath"] == sidecar_config.RUNNER_TLS_MOUNT_PATH
    )
    volumes = [
        _with_secret(volume, secret) if volume["name"] == tls_volume else volume
        for volume in spec["volumes"]
        if volume["name"] in mounted
    ]
    runtime = spec["containers"][0]
    workload = {
        "name": "workload",
        "image": runtime["image"],
        "imagePullPolicy": "IfNotPresent",
        "command": ["bash", "-c", "trap 'exit 0' TERM; sleep infinity & wait"],
        "securityContext": runtime.get("securityContext", {}),
    }
    copied = ("serviceAccountName", "automountServiceAccountToken", "securityContext", "imagePullSecrets")
    return {
        "metadata": {"labels": box_labels},
        "spec": {
            **{key: spec[key] for key in copied if key in spec},
            "initContainers": [sidecar],
            "containers": [workload],
            "volumes": volumes,
        },
    }


async def two_sandboxes_act_as_one_kubernetes_account_and_one_loses_it(
    cluster: Cluster, sandbox: Sandboxes, *, reader_svid_secret: str
) -> None:
    """Two Sandboxes act as one shared ServiceAccount through the proxy's impersonation, and
    removing one's use rule refuses it on its next request while the other keeps the account.

    `kubectl auth whoami` is a SelfSubjectReview, so its answer is the username the API server
    authorized the request as: the impersonated account, not the proxy. The k3s API server keeps
    no audit log, so the proxy's half of the pair is checked in the decision history instead.
    """
    first, second = await asyncio.gather(sandbox("systest-account-first"), sandbox("systest-account-second"))
    suffix = secrets.token_hex(4)
    account = f"shared-{suffix}"
    credential = f"k8s-account-{account}"
    accounts = kubernetes_accounts_namespace(cluster.namespace)
    username = f"system:serviceaccount:{accounts}:{account}"
    async with standing_account(cluster, account, credential) as policies:
        revoked = await policies.create_binding(f"{credential}-first", sandbox=first, policy_sets=[credential])
        await policies.create_binding(f"{credential}-second", sandbox=second, policy_sets=[credential])

        with tracer.start_as_current_span(
            "system_test.egress.account.observe", record_exception=False, set_status_on_exception=False
        ):
            async for attempt in AsyncRetrying(
                stop=stop_after_delay(BINDING_SECONDS), wait=wait_fixed(1), reraise=True
            ):
                with attempt:
                    for view in (first, second):
                        assert await _whoami(cluster, view, credential) == username
        for view in (first, second):
            acted = await decision_for(cluster, view, KUBERNETES_HOST, reader_svid_secret=reader_svid_secret)
            assert acted.outcome == Decision.OUTCOME_ALLOW, f"{acted!r}"
            assert acted.policy == credential, f"{acted!r}"
            assert acted.substituted, f"{acted!r}"
            assert (acted.impersonated.namespace, acted.impersonated.name) == (accounts, account), (
                f"the decision does not name the impersonated account: {acted!r}"
            )

        await policies.revoke_binding(revoked)

        async def check_access_lost() -> None:
            with tracer.start_as_current_span(
                "system_test.egress.account.denied", record_exception=False, set_status_on_exception=False
            ):
                async for attempt in AsyncRetrying(
                    stop=stop_after_delay(BINDING_SECONDS), wait=wait_fixed(1), reraise=True
                ):
                    with attempt:
                        after = datetime.now(UTC)
                        try:
                            still = await _whoami(cluster, first, credential)
                        except RuntimeError:
                            still = None
                        assert still is None, f"{first.name} still acts as {still} after losing its rule"
            refused = await decision_for(
                cluster, first, KUBERNETES_HOST, reader_svid_secret=reader_svid_secret, after=after
            )
            assert refused.outcome == Decision.OUTCOME_DENY, f"{refused!r}"
            assert refused.reason == Decision.REASON_NO_RULE, f"{refused!r}"
            assert await _whoami(cluster, second, credential) == username

        await check_access_lost()

        # Restore the first caller for a real, bounded interval. No revoke or sweeper trigger.
        deadline = datetime.now(UTC) + timedelta(seconds=BINDING_SECONDS)
        await policies.create_identity_binding(
            f"{credential}-temporary", identity_name=first.identity_name, policy_sets=[credential], expires_at=deadline
        )
        async for attempt in AsyncRetrying(stop=stop_after_delay(BINDING_SECONDS), wait=wait_fixed(1), reraise=True):
            with attempt:
                assert await _whoami(cluster, first, credential) == username
        assert datetime.now(UTC) < deadline
        await asyncio.sleep((deadline - datetime.now(UTC)).total_seconds())
        await check_access_lost()


async def a_command_box_presents_its_own_svid(
    cluster: Cluster, view: environment_service_pb2.EnvironmentDescriptor, policy_objects: PolicyObjects
) -> None:
    """A box the sandbox Actions create for a Sandbox presents its own WorkloadCredential's SVID,
    subject the caller: rules, Kubernetes substitution and refusals as the caller, no credential in
    the workload container, and nothing once its record is revoked."""
    async with create_kubernetes_probe(cluster, view) as (configmap, namespace, expected, account, policy_set):
        assert view.identity_name
        caller = view.identity_name
        set_name, binding_name = await policy_objects.bind(
            view, "box", [{"type": "exact_actions", "actions": {_SANDBOX_GROUP: ["create"]}}]
        )

        async def read_action_policy() -> action_service_pb2.CallerActionPolicy:
            printed = await cluster.exec(
                view.kubernetes_diagnostics.pod.name, CLI, "--json", "actions", "policy", container=_RUNNER_CONTAINER
            )
            policy = action_service_pb2.CallerActionPolicy()
            json_format.Parse(one(line for line in printed.splitlines() if line.startswith("{")), policy)
            return policy

        await policy_objects.wait_for_effective_policy(
            read_action_policy, identity_name=caller, binding_sets={binding_name: {set_name}}
        )
        box = "svid-" + secrets.token_hex(4)
        pod = f"{caller}-{box}"

        async def in_box(*command: str) -> str:
            return await cluster.exec(pod, *command, container=_BOX_CONTAINER)

        try:
            printed = await cluster.exec(
                view.kubernetes_diagnostics.pod.name,
                CLI,
                "--json",
                *submission(
                    _SANDBOX_GROUP,
                    "create",
                    {"name": box, "template": svid_box.TEMPLATE},
                    title="Create an SVID box",
                    wait=True,
                ),
                container=_RUNNER_CONTAINER,
            )
            receipt = json_format.Parse(
                one(line for line in printed.splitlines() if line.startswith("{")), action_service_pb2.ActionRequest()
            )
            assert receipt.state == action_service_pb2.ACTION_STATE_SUCCEEDED, printed
            await cluster.kubectl("wait", "--for=condition=Ready", "pod/" + pod, "--timeout=120s")
            record = await live_registration(cluster, pod)
            box_identity = record["spec"]["subject"]["identity"]
            assert box_identity["name"] == caller
            assert box_identity["uid"]
            assert record["spec"]["pod"]["name"] == pod

            await wait_for_kubernetes_probe(
                in_box, configmap=configmap, namespace=namespace, value=expected, credential=policy_set
            )
            rules = json.loads(await in_box(CLI, "egress", "rules", "--json"))
            assert rules["identity"] == {"name": caller, "uid": box_identity["uid"]}
            credential = one(
                rule["credential"]
                for policy in rules["policies"]
                for rule in policy["rules"]
                if KUBERNETES_HOST in rule["hosts"]
            )
            assert credential["kubernetesServiceAccount"] == {
                "namespace": kubernetes_accounts_namespace(cluster.namespace),
                "name": account,
            }
            actual = await in_box(
                "kubectl",
                f"--server=https://{KUBERNETES_HOST}",
                f"--token={credential['placeholder']}",
                "get",
                "configmap",
                configmap,
                "-n",
                namespace,
                "-o",
                "jsonpath={.data.value}",
            )
            assert actual == expected
            curl = ("curl", "--silent", "--output", "/dev/null", "--write-out", "%{http_code}", "--max-time", "15")
            assert await in_box(*curl, "http://unlisted.test/") == "403"
            await in_box(
                "/bin/bash",
                "-c",
                f"test ! -e {_BOX_SVID_DIR} && test ! -e /run/agentplane/environment-runtime-tls/tls.key",
            )

            # Revoked, as dispose does first; the Pod stays, and its SVID now names no registration.
            await _revoke_box_registration(cluster, pod)
            await in_box("/bin/bash", "-c", f"! {CLI} egress rules --json >/dev/null 2>&1")
        finally:
            with contextlib.suppress(LookupError):
                await _revoke_box_registration(cluster, pod)
            await cluster.kubectl("delete", "pod", pod, "--wait=true", "--timeout=60s", "--ignore-not-found")


async def _revoke_box_registration(cluster: Cluster, pod: str) -> None:
    """Revoke the box's live registration as the Action Service; LookupError when it has none."""
    record = await live_registration(cluster, pod)
    subject = record["spec"]["subject"]["identity"]
    pod_uid = json.loads(await cluster.kubectl("get", "pod", pod, "-o", "json"))["metadata"]["uid"]
    async with actions_policy_client(cluster) as actions:
        await actions.revoke_action_box_registration(
            policy_service_pb2.WorkloadRegistrationOwner(
                namespace=cluster.namespace,
                name=pod,
                subject=identity_pb2.Identity(name=subject["name"], uid=subject["uid"]),
            ),
            record_uid=record["metadata"]["uid"],
            pod_uid=pod_uid,
            credential_id=record["status"]["credentialID"],
        )


async def a_standing_workload_authenticates_by_its_svid_and_its_prune_revokes(
    cluster: Cluster, view: environment_service_pb2.EnvironmentDescriptor
) -> None:
    """Two replicas of a Deployment share a standing registration: no owner and no binding, so its
    Secret name is stable and no Pod is proven. Both authenticate as its subject, and revoking the
    registration, as its declaration's deletion does, revokes both."""
    name = "standing-" + secrets.token_hex(6)
    assert view.identity_name
    # The policy-manager test client stands in for the Crossplane provider's declaration.
    owner = policy_service_pb2.StandingWorkloadRegistration(
        namespace=cluster.namespace, name=name, declaration_uid=str(uuid4())
    )
    async with policy_manager_client(cluster) as policy:
        identity = await policy.get_identity(view.identity_name)
        assert identity is not None
        registration = await policy.ensure_standing_registration(
            owner, identity_name=view.identity_name, identity_uid=identity.identity.uid
        )
        try:
            async for attempt in AsyncRetrying(
                stop=stop_after_delay(_STANDING_SECONDS), wait=wait_fixed(1), reraise=True
            ):
                with attempt:
                    assert (await policy.get_standing_registration(owner)).ready
            status = (await live_registration(cluster, name))["status"]
            assert status["secretName"] == f"svid-{name}"
            assert "acceptedBinding" not in status
            runner = json.loads(await cluster.kubectl("get", "pod", view.kubernetes_diagnostics.pod.name, "-o", "json"))
            box_labels = json.loads(await cluster.kubectl("get", "podtemplate", "sandbox", "-o", "json"))["template"][
                "metadata"
            ]["labels"]
            template = _standing_pod_spec(runner, {**box_labels, "app": name}, status["secretName"])
            await cluster.kubectl(
                "create",
                "-f",
                "-",
                body={
                    "apiVersion": "apps/v1",
                    "kind": "Deployment",
                    "metadata": {"name": name},
                    "spec": {"replicas": 2, "selector": {"matchLabels": {"app": name}}, "template": template},
                },
            )
            await cluster.kubectl("rollout", "status", f"deployment/{name}", "--timeout=180s", timeout_s=200)
            pods = [
                pod["metadata"]["name"]
                for pod in json.loads(await cluster.kubectl("get", "pods", "-l", f"app={name}", "-o", "json"))["items"]
                if not pod["metadata"].get("deletionTimestamp")
            ]
            assert len(pods) == 2, pods
            for pod in pods:
                # Authenticated as the subject, whose policies name no such host.
                assert await _egress_refusal(cluster, pod, f"http://{UNLISTED_HOST}/") == "no-rule"
                # This Identity has no Kubernetes host grant, even when the request presents a placeholder.
                assert (
                    await _egress_refusal(
                        cluster,
                        pod,
                        f"https://{KUBERNETES_HOST}/api",
                        f"Authorization: Bearer {placeholder_of('kubernetes-workload')}",
                    )
                    == "no-rule"
                )
            await policy.revoke_standing_registration(owner, record_uid=registration.uid)
            for pod in pods:
                assert await _egress_refusal(cluster, pod, f"http://{UNLISTED_HOST}/") == "token-rejected"
        finally:
            await cluster.kubectl("delete", "deployment", name, "--ignore-not-found", "--wait=true", "--timeout=60s")
            await policy.revoke_standing_registration(owner, record_uid=registration.uid)
