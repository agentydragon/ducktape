"""A running Session across an isolated PolicyService registration database handoff."""

import asyncio
import base64
import hashlib
import json
import os
from collections.abc import AsyncIterator
from contextlib import AsyncExitStack, asynccontextmanager
from pathlib import Path
from typing import Any, NamedTuple
from uuid import uuid4

import pytest
import pytest_bazel
import yaml
from google.protobuf.json_format import Parse
from python.runfiles import Runfiles
from tenacity import AsyncRetrying, retry_if_exception_type, retry_if_result, stop_after_delay, wait_fixed

from agentplane.action_service.api.contracts import action_service_pb2
from agentplane.crd_group import GROUP
from agentplane.system_tests.deployment import svid_box
from agentplane.system_tests.deployment.pytest_plugin import load_stack_inputs
from agentplane.system_tests.deployment.stack import StackInputs
from agentplane.system_tests.driver.action_cli import CLI, submission
from agentplane.system_tests.driver.cleanup_diagnostics import cleanup_without_masking
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.identity import sandbox_identity
from agentplane.system_tests.driver.native_platform import NativePlatformClients, native_platform_clients
from agentplane.system_tests.driver.native_sandbox import native_sandbox_scope
from agentplane.system_tests.driver.policy_objects import PolicyObjects
from agentplane.system_tests.driver.sandbox import ENVIRONMENT_RUNTIME_CONTAINER, Sandboxes
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios.workload_session import LiveWorkloadSession, live_workload_session
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
pytest_plugins = ("agentplane.system_tests.deployment.pytest_plugin",)

_TLS_MOUNT = "/run/agentplane/environment-runtime-tls"
_FENCE = "agentplane-workload-registration-fence"
_FENCE_MESSAGE = "Native workload registrations are frozen for the authority handoff."
_FENCE_PROBE_ROLE = "registration-handoff-fence-probe"
_OWNER_MARK = "agentplane.allegedly.works/registration-owner"
_POD_CREDENTIAL = "agentplane.allegedly.works/environment-runtime-credential"
_REGISTRATION_UID = "agentplane.allegedly.works/workload-credential-uid"
_ACTION_BOX_REGISTRATION_UID = "sandbox-actions.agentplane.allegedly.works/workload-credential-uid"
_BOX_DELETE_FENCE = "systest-hold-action-box-delete"
_BOX_DELETE_MESSAGE = "The fixture is holding deletion of this Action box."
_ISSUANCE_GATE = "systest-hold-workload-tls-secret"
_ISSUANCE_MESSAGE = "The fixture is holding publication of this workload TLS Secret."
_CERTIFICATE_CREDENTIAL = "agentplane.allegedly.works/workload-credential-id"
_POLICY_CONTROLLER = "deployment/policy-controller"
_POLICY_CONTAINER = "policy-controller"
_POLICY_SELECTOR = "app.kubernetes.io/name=policy-controller"
_POLICY_LEASE = "lease/agentplane-policy-controller"


@pytest.fixture(scope="session")
def stack_inputs(runfiles: Runfiles, k3s_binary: Path) -> StackInputs:
    inputs = load_stack_inputs(runfiles, k3s_binary)
    # History ingress authenticates the Runtime independently of the Session and Actions RPCs.
    # Each workload reader must resolve the database record once the native record is removed.
    settings_patches: list[tuple[str, str, dict[str, Any]]] = [
        (
            "policy-controller-settings",
            "config.yaml",
            {
                "workload_reader_namespaces": {
                    "spiffe://agentplane/actions": [inputs.fixture.namespace],
                    "spiffe://agentplane/history-ingress": [inputs.fixture.namespace],
                    "spiffe://agentplane/llm-ingress": [inputs.fixture.namespace],
                },
                "workload_writer_namespaces": {
                    "sandbox_controller": [inputs.fixture.namespace],
                    "actions": [inputs.fixture.namespace],
                },
                "binding_sweep_interval_seconds": 2,
            },
        ),
        ("history-service-config", "config.yaml", {"resolve_workloads_via_policy_service": True}),
        ("llm-ingress-settings", "settings.yaml", {"resolve_workloads_via_policy_service": True}),
        ("actions-settings", "settings.yaml", {"policy_service_workload_writer": True}),
    ]
    # The fixture's writer requests the native registration before the handoff. After
    # import the fence still refuses its native writes and the writer uses PostgreSQL.
    (issuer_role,) = (
        item
        for item in inputs.fixture.objects
        if item["kind"] == "Role"
        and item["metadata"].get("namespace") == inputs.fixture.namespace
        and item["metadata"]["name"] == "policy-controller-workload-credentials"
    )
    issuer_role["rules"].extend(
        [
            {"apiGroups": [GROUP], "resources": ["workloadcredentials"], "verbs": ["create", "update", "delete"]},
            {"apiGroups": [GROUP], "resources": ["sandboxes/finalizers"], "verbs": ["update"]},
        ]
    )
    (actions_role,) = (
        item
        for item in inputs.fixture.objects
        if item["kind"] == "Role"
        and item["metadata"].get("namespace") == inputs.fixture.namespace
        and item["metadata"]["name"] == "actions"
    )
    (actions_registration_rule,) = (
        rule
        for rule in actions_role["rules"]
        if rule["apiGroups"] == [GROUP]
        and rule["resources"] == ["workloadcredentials"]
        and {"create", "update", "delete"} <= set(rule["verbs"])
    )
    actions_registration_rule["verbs"] = [
        verb for verb in actions_registration_rule["verbs"] if verb not in {"create", "update", "delete"}
    ]
    for name, filename, patch in settings_patches:
        (config,) = (
            item
            for item in inputs.fixture.objects
            if item["kind"] == "ConfigMap"
            and item["metadata"].get("namespace") == inputs.fixture.namespace
            and item["metadata"]["name"] == name
        )
        settings = yaml.safe_load(config["data"][filename])
        if "workload_reader_namespaces" in patch:
            patch["workload_reader_namespaces"] = (
                settings["workload_reader_namespaces"] | patch["workload_reader_namespaces"]
            )
        if "workload_writer_namespaces" in patch:
            patch["workload_writer_namespaces"] = (
                settings.get("workload_writer_namespaces", {}) | patch["workload_writer_namespaces"]
            )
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


async def _transfer_owner_and_remove_native(
    cluster: Cluster, sandbox_name: str, registration_uid: str, secret_name: str
) -> str:
    async def certificate() -> dict[str, Any]:
        value = json.loads(await cluster.kubectl("get", "certificate.cert-manager.io", secret_name, "-o", "json"))
        assert isinstance(value, dict)
        return value

    original = await certificate()
    assert [owner["uid"] for owner in original["metadata"]["ownerReferences"]] == [registration_uid]
    role = "certificate-ownership-handoff-probe"
    account = f"{cluster.namespace}:policy-controller"
    await cluster.kubectl(
        "create",
        "role",
        role,
        "--verb=patch",
        "--resource=certificates.cert-manager.io",
        f"--resource-name={secret_name}",
    )
    try:
        await cluster.kubectl("create", "rolebinding", role, f"--role={role}", f"--serviceaccount={account}")
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(20), wait=wait_fixed(1), retry=retry_if_exception_type(RuntimeError), reraise=True
        ):
            with attempt:
                await cluster.kubectl(
                    "auth",
                    "can-i",
                    "patch",
                    f"certificates.cert-manager.io/{secret_name}",
                    f"--as=system:serviceaccount:{account}",
                )
        assert (
            await cluster.exec(
                "deployment/policy-controller",
                "/usr/local/bin/policy-controller",
                "--fixture-transfer-workload-certificate",
                cluster.namespace,
                sandbox_name,
            )
            == f"transferred {registration_uid}"
        )
    finally:
        await cluster.kubectl("delete", f"rolebinding/{role}", f"role/{role}", "--ignore-not-found")

    detached = await certificate()
    assert detached["metadata"]["uid"] == original["metadata"]["uid"]
    assert detached["metadata"]["annotations"][_OWNER_MARK] == registration_uid
    assert not detached["metadata"].get("ownerReferences")
    assert detached["spec"] == original["spec"]
    assert detached["status"]["revision"] == original["status"]["revision"]

    # Permit just this fixture admin to delete the imported incarnation; the fence
    # still denies native creates, changes, and deletion of any other UID.
    who = json.loads(await cluster.kubectl("auth", "whoami", "-o", "json"))["status"]["userInfo"]["username"]
    cleanup_match = (
        f"!(request.operation == 'DELETE' && (!has(request.subResource) || request.subResource == '') "
        f"&& request.name == {json.dumps(sandbox_name)} && request.userInfo.username == {json.dumps(who)} "
        f"&& oldObject.metadata.uid == {json.dumps(registration_uid)})"
    )
    await cluster.kubectl(
        "patch",
        "validatingadmissionpolicy",
        _FENCE,
        "--type=json",
        "-p",
        json.dumps(
            [
                {
                    "op": "add",
                    "path": "/spec/matchConditions/-",
                    "value": {"name": "fixture-imported-record-cleanup", "expression": cleanup_match},
                }
            ]
        ),
    )
    native = f"/apis/{GROUP}/v1alpha1/namespaces/{cluster.namespace}/workloadcredentials/{sandbox_name}"
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(30), wait=wait_fixed(1), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            try:
                await cluster.kubectl(
                    "delete",
                    "--raw",
                    native,
                    "-f",
                    "-",
                    body={"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": {"uid": registration_uid}},
                )
            except RuntimeError as error:
                if _FENCE_MESSAGE not in str(error):
                    raise
                raise AssertionError("waiting for the exact cleanup exception") from error
    await cluster.kubectl("wait", "--for=delete", f"workloadcredential/{sandbox_name}", "--timeout=30s")
    assert await cluster.kubectl("get", "workloadcredential", sandbox_name, "--ignore-not-found") == ""
    uid = detached["metadata"]["uid"]
    assert isinstance(uid, str)
    return uid


class _PolicyLeader(NamedTuple):
    lease_uid: str
    transitions: int
    pod_name: str
    pod_uid: str


async def _policy_pods(cluster: Cluster) -> list[dict[str, Any]]:
    items = json.loads(await cluster.kubectl("get", "pods", "-l", _POLICY_SELECTOR, "-o", "json", timeout_s=5))["items"]
    assert isinstance(items, list)
    return items


def _policy_image(pod_spec: dict[str, Any]) -> str:
    (image,) = [c["image"] for c in pod_spec["containers"] if c["name"] == _POLICY_CONTAINER]
    assert isinstance(image, str)
    return image


async def _policy_leader(cluster: Cluster) -> _PolicyLeader:
    lease = json.loads(await cluster.kubectl("get", _POLICY_LEASE, "-o", "json", timeout_s=5))
    # client-go prefixes its unique election identity with the Pod hostname.
    name = lease["spec"]["holderIdentity"].split("_", 1)[0]
    ready = [
        pod
        for pod in await _policy_pods(cluster)
        if pod["metadata"]["name"] == name
        and not pod["metadata"].get("deletionTimestamp")
        and any(c["type"] == "Ready" and c["status"] == "True" for c in pod["status"].get("conditions", []))
    ]
    assert len(ready) == 1, f"lease holder {name} is not a Ready Policy Controller Pod"
    return _PolicyLeader(lease["metadata"]["uid"], lease["spec"]["leaseTransitions"], name, ready[0]["metadata"]["uid"])


async def _roll_policy_leader(
    cluster: Cluster, *, image: str | None = None, evidence: str = "policy-leader-transition.json"
) -> _PolicyLeader:
    before = await _policy_leader(cluster)
    if image is None:
        await cluster.kubectl("rollout", "restart", _POLICY_CONTROLLER)
    else:
        await cluster.kubectl("set", "image", _POLICY_CONTROLLER, f"{_POLICY_CONTAINER}={image}")
    await cluster.wait_for_rollout(_POLICY_CONTROLLER)
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(45), wait=wait_fixed(1), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            after = await _policy_leader(cluster)
            assert after.lease_uid == before.lease_uid, "the rollout replaced the leader Lease"
            assert after.transitions > before.transitions, "the Lease did not record a transition"
            assert after.pod_name != before.pod_name, "the original Pod still holds the Lease"
            assert after.pod_uid != before.pod_uid, "the original Pod still holds the Lease"
    (undeclared_outputs_dir() / evidence).write_text(
        json.dumps({"before": before._asdict(), "after": after._asdict()}, indent=2) + "\n"
    )
    return after


async def _assert_native_issuer_drained(cluster: Cluster, compatible_image: str) -> set[str]:
    pods = await _policy_pods(cluster)
    assert pods, "no Policy Controller Pods remain"
    # Do not filter by readiness or deletion timestamp: a terminating old Pod can still write.
    assert all(_policy_image(pod["spec"]) == compatible_image for pod in pods), "old issuer Pods still exist"
    deployment = json.loads(await cluster.kubectl("get", _POLICY_CONTROLLER, "-o", "json", timeout_s=5))
    assert _policy_image(deployment["spec"]["template"]["spec"]) == compatible_image
    assert deployment["status"]["observedGeneration"] == deployment["metadata"]["generation"]
    replica_sets = json.loads(await cluster.kubectl("get", "replicasets", "-o", "json", timeout_s=5))["items"]
    old_sets = [
        replica_set
        for replica_set in replica_sets
        if any(
            owner.get("controller") and owner["uid"] == deployment["metadata"]["uid"]
            for owner in replica_set["metadata"].get("ownerReferences", [])
        )
        and _policy_image(replica_set["spec"]["template"]["spec"]) != compatible_image
    ]
    assert old_sets, "the fixture must exercise a retained legacy ReplicaSet"
    for replica_set in old_sets:
        assert replica_set["spec"]["replicas"] == 0
        assert replica_set["status"].get("replicas", 0) == 0
    return {pod["metadata"]["uid"] for pod in pods}


def _policy_image_id(pod: dict[str, Any]) -> str:
    (image_id,) = [c["imageID"] for c in pod["status"]["containerStatuses"] if c["name"] == _POLICY_CONTAINER]
    assert isinstance(image_id, str)
    assert image_id
    return image_id


async def _drain_native_issuer(cluster: Cluster, original: _PolicyLeader) -> None:
    native_image = os.environ["NATIVE_POLICY_IMAGE"]
    compatible_image = os.environ["COMPATIBLE_POLICY_IMAGE"]
    assert await _policy_leader(cluster) == original
    (old_pod,) = [pod for pod in await _policy_pods(cluster) if pod["metadata"]["uid"] == original.pod_uid]
    assert _policy_image(old_pod["spec"]) == native_image
    original_image_id = _policy_image_id(old_pod)
    # The ordinary image is really serving before the roll; the test must refuse to import here.
    with pytest.raises(AssertionError, match="old issuer Pods still exist"):
        await _assert_native_issuer_drained(cluster, compatible_image)
    assert (
        await _policy_sql(cluster, "SELECT phase || ':' || epoch FROM workload_registration_authority")
        == "kubernetes:1"
    )
    successor = await _roll_policy_leader(
        cluster, image=compatible_image, evidence="native-issuer-leader-transition.json"
    )
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(45), wait=wait_fixed(1), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            pod_uids = await _assert_native_issuer_drained(cluster, compatible_image)
            assert original.pod_uid not in pod_uids
            assert successor.pod_uid in pod_uids
    assert (
        await _policy_sql(cluster, "SELECT phase || ':' || epoch FROM workload_registration_authority")
        == "kubernetes:1"
    )
    (new_pod,) = [pod for pod in await _policy_pods(cluster) if pod["metadata"]["uid"] == successor.pod_uid]
    assert _policy_image_id(new_pod) != original_image_id


async def _assert_new_issuance(cluster: Cluster, sandbox_name: str, pod_name: str) -> None:
    # This Pod did not exist at import. It can become Ready only after the worker discovers
    # the new DB row, commits the ID, and observes cert-manager issuing into its Secret.
    pod = json.loads(await cluster.kubectl("get", "pod", pod_name, "-o", "json"))
    credential_id = pod["metadata"]["labels"][_POD_CREDENTIAL]
    certificates = json.loads(
        await cluster.kubectl(
            "get", "certificates.cert-manager.io", "-l", f"{_CERTIFICATE_CREDENTIAL}={credential_id}", "-o", "json"
        )
    )
    (certificate,) = certificates["items"]
    assert not certificate["metadata"].get("ownerReferences")
    assert certificate["metadata"]["annotations"][_OWNER_MARK]
    assert certificate["spec"]["uris"] == [f"spiffe://agentplane/{cluster.namespace}/{sandbox_name}/{credential_id}"]
    assert any(c["type"] == "Ready" and c["status"] == "True" for c in certificate["status"]["conditions"])
    assert await cluster.kubectl("get", "workloadcredential", sandbox_name, "--ignore-not-found") == ""
    await _fresh_egress_connect(
        cluster, pod_name, (await _secret_certificate(cluster, certificate["spec"]["secretName"]))[1]
    )


async def _set_direct_registration_writes(cluster: Cluster, *, allow: bool) -> None:
    obj = json.loads(await cluster.kubectl("get", "role", "environments", "-o", "json"))
    (rule,) = (rule for rule in obj["rules"] if rule["resources"] == ["workloadcredentials"])
    reads = ["get", "list", "watch"]
    rule["verbs"] = [*reads, "create", "update", "delete"] if allow else reads
    await cluster.kubectl("replace", "-f", "-", body=obj)


async def _set_policy_registration_writes(cluster: Cluster, *, allow: bool) -> None:
    # Leave issuer reads and status intact while proving the rollback is independent of the RPC writer.
    role = "policy-controller-workload-credentials"
    obj = json.loads(await cluster.kubectl("get", "role", role, "-o", "json"))
    rule = {"apiGroups": [GROUP], "resources": ["workloadcredentials"], "verbs": ["create", "update", "delete"]}
    assert (rule in obj["rules"]) != allow
    if allow:
        obj["rules"].append(rule)
    else:
        obj["rules"].remove(rule)
    await cluster.kubectl("replace", "-f", "-", body=obj)


async def _roll_registration_writer(cluster: Cluster, *, policy_service: bool) -> None:
    config_map = "environments-settings"
    obj = json.loads(await cluster.kubectl("get", "configmap", config_map, "-o", "json"))
    config = yaml.safe_load(obj["data"]["config.yaml"])
    config["policy_service_workload_writer"] = policy_service
    await cluster.kubectl(
        "patch",
        "configmap",
        config_map,
        "--type=merge",
        "-p",
        json.dumps({"data": {"config.yaml": yaml.safe_dump(config)}}),
    )
    await cluster.kubectl("rollout", "restart", "deployment/environments")
    await cluster.wait_for_rollout("deployment/environments")


async def _assert_native_registration_lifecycle(cluster: Cluster, platform: NativePlatformClients, name: str) -> None:
    async with native_sandbox_scope(cluster, platform) as create:
        await _check_native_registration_lifecycle(cluster, platform, create, name)


async def _check_native_registration_lifecycle(
    cluster: Cluster, platform: NativePlatformClients, create: Sandboxes, name: str
) -> None:
    view = await create(name)
    identity = await sandbox_identity(cluster, view)
    registration = json.loads(await cluster.kubectl("get", "workloadcredential", name, "-o", "json"))
    sandbox = json.loads(await cluster.kubectl("get", "sandbox", name, "-o", "json"))
    assert registration["metadata"]["ownerReferences"] == [
        {
            "apiVersion": sandbox["apiVersion"],
            "kind": "Sandbox",
            "name": name,
            "uid": view.target.uid,
            "controller": True,
            "blockOwnerDeletion": True,
        }
    ]
    assert registration["spec"]["subject"]["identity"] == {"name": identity.name, "uid": identity.uid}
    binding = {"podUID": view.kubernetes_diagnostics.pod.uid}
    assert registration["spec"]["binding"] == registration["status"]["acceptedBinding"] == binding
    assert _ready(registration["status"])
    assert await platform.environment.get_environment_identity_record(view.target) == identity

    # Revocation must remove the registration while the exact owner still exists, not via owner GC.
    await platform.environment.suspend_environment(view.target)
    async for attempt in AsyncRetrying(
        stop=stop_after_delay(90), wait=wait_fixed(1), retry=retry_if_exception_type(AssertionError), reraise=True
    ):
        with attempt:
            assert await cluster.kubectl("get", "workloadcredential", name, "--ignore-not-found") == ""
    owner = json.loads(await cluster.kubectl("get", "sandbox", name, "-o", "json"))
    assert owner["metadata"]["uid"] == view.target.uid
    assert "deletionTimestamp" not in owner["metadata"]
    assert await platform.environment.get_environment_identity_record(view.target) is None


@asynccontextmanager
async def _hold_tls_secret(cluster: Cluster, sandbox_name: str) -> AsyncIterator[None]:
    """Hold cert-manager's final Secret create, with real request processing still running."""
    api_version = "admissionregistration.k8s.io/v1"
    prefix = f"svid-{sandbox_name}-"
    # cert-manager uses an additional random suffix on its temporary private-key Secret.
    target_name = f"^{prefix}[0-9a-f]{{32}}$"

    async def remove() -> None:
        await cluster.kubectl(
            "delete",
            f"validatingadmissionpolicybinding/{_ISSUANCE_GATE}",
            f"validatingadmissionpolicy/{_ISSUANCE_GATE}",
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
                        "metadata": {"name": _ISSUANCE_GATE},
                        "spec": {
                            "failurePolicy": "Fail",
                            "matchConstraints": {
                                "resourceRules": [
                                    {
                                        "apiGroups": [""],
                                        "apiVersions": ["v1"],
                                        "operations": ["CREATE"],
                                        "resources": ["secrets"],
                                        "scope": "Namespaced",
                                    }
                                ]
                            },
                            "matchConditions": [
                                {
                                    "name": "test-issued-secret",
                                    "expression": (
                                        f"request.namespace == {json.dumps(cluster.namespace)} && "
                                        f"object.metadata.name.matches({json.dumps(target_name)})"
                                    ),
                                }
                            ],
                            "validations": [{"expression": "false", "message": _ISSUANCE_MESSAGE}],
                        },
                    },
                    {
                        "apiVersion": api_version,
                        "kind": "ValidatingAdmissionPolicyBinding",
                        "metadata": {"name": _ISSUANCE_GATE},
                        "spec": {"policyName": _ISSUANCE_GATE, "validationActions": ["Deny"]},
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
                        "create",
                        "secret",
                        "generic",
                        f"{prefix}{'0' * 32}",
                        "--dry-run=server",
                        "--from-literal=probe=yes",
                    )
                except RuntimeError as error:
                    if _ISSUANCE_MESSAGE not in str(error):
                        raise
                else:
                    raise AssertionError("the workload Secret gate is not active")
        yield
    except BaseException as error:
        await cleanup_without_masking(error, remove)
        raise
    else:
        await remove()


def _ready(status: dict[str, Any]) -> bool:
    return any(c["type"] == "Ready" and c["status"] == "True" for c in status.get("conditions", []))


async def _policy_sql(cluster: Cluster, statement: str) -> str:
    return await cluster.exec(
        "deployment/postgres",
        "psql",
        "--host=/tmp",
        "--username=fixture_admin",
        "--dbname=policy",
        "--no-psqlrc",
        "--tuples-only",
        "--no-align",
        "--set=ON_ERROR_STOP=1",
        "--command",
        statement,
    )


async def _registration_rows(cluster: Cluster, sandbox_name: str) -> list[dict[str, Any]]:
    # Read the disposable database directly: the writer RPC intentionally does not expose a
    # pending credential ID or the URI ledger. Include revoked rows to catch a replacement.
    rows = await _policy_sql(
        cluster,
        """SELECT coalesce(jsonb_agg(jsonb_build_object(
             'uid', uid, 'object', object, 'revoked', revoked,
             'issued_uris', ARRAY(SELECT uri FROM workload_registration_issued_uri
                                  WHERE registration_uid = workload_registration.uid ORDER BY uri))), '[]')
           FROM workload_registration""",
    )
    return [
        row
        for row in json.loads(rows)
        if row["object"]["metadata"]["name"] == sandbox_name
        and row["object"]["metadata"]["namespace"] == cluster.namespace
    ]


@asynccontextmanager
async def _hold_box_delete(cluster: Cluster, pod_name: str, pod_uid: str) -> AsyncIterator[None]:
    """Refuse deletion of this Pod at admission so kubelet never starts terminating it."""

    async def wait_for_fence(*, active: bool) -> None:
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(30),
            wait=wait_fixed(0.25),
            retry=retry_if_exception_type(AssertionError),
            reraise=True,
        ):
            with attempt:
                try:
                    await cluster.kubectl("delete", "pod", pod_name, "--dry-run=server", "--wait=false")
                except RuntimeError as error:
                    if _BOX_DELETE_MESSAGE not in str(error):
                        raise
                    assert active, "the Pod deletion fence is still active"
                else:
                    assert not active, "the Pod deletion fence is not active yet"

    async def remove() -> None:
        await cluster.kubectl(
            "delete",
            f"validatingadmissionpolicybinding/{_BOX_DELETE_FENCE}",
            f"validatingadmissionpolicy/{_BOX_DELETE_FENCE}",
            "--ignore-not-found",
        )
        await wait_for_fence(active=False)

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
                        "apiVersion": "admissionregistration.k8s.io/v1",
                        "kind": "ValidatingAdmissionPolicy",
                        "metadata": {"name": _BOX_DELETE_FENCE},
                        "spec": {
                            "failurePolicy": "Fail",
                            "matchConstraints": {
                                "resourceRules": [
                                    {
                                        "apiGroups": [""],
                                        "apiVersions": ["v1"],
                                        "operations": ["DELETE"],
                                        "resources": ["pods"],
                                        "scope": "Namespaced",
                                    }
                                ]
                            },
                            "matchConditions": [
                                {
                                    "name": "exact-box",
                                    "expression": (
                                        f"request.namespace == {json.dumps(cluster.namespace)} && "
                                        f"oldObject.metadata.uid == {json.dumps(pod_uid)}"
                                    ),
                                }
                            ],
                            "validations": [{"expression": "false", "message": _BOX_DELETE_MESSAGE}],
                        },
                    },
                    {
                        "apiVersion": "admissionregistration.k8s.io/v1",
                        "kind": "ValidatingAdmissionPolicyBinding",
                        "metadata": {"name": _BOX_DELETE_FENCE},
                        "spec": {"policyName": _BOX_DELETE_FENCE, "validationActions": ["Deny"]},
                    },
                ],
            },
        )
        await wait_for_fence(active=True)
        yield
    except BaseException as error:
        await cleanup_without_masking(error, remove)
        raise
    else:
        await remove()


async def _assert_actions_writer_mode(cluster: Cluster, config_map: str, *, policy_service: bool) -> None:
    settings = json.loads(await cluster.kubectl("get", "configmap", config_map, "-o", "json"))
    assert yaml.safe_load(settings["data"]["settings.yaml"])["policy_service_workload_writer"] is policy_service
    deployment = json.loads(await cluster.kubectl("get", "deployment/actions", "-o", "json"))
    desired = deployment["spec"]["replicas"]
    assert deployment["status"]["observedGeneration"] == deployment["metadata"]["generation"]
    assert deployment["status"]["updatedReplicas"] == desired
    assert deployment["status"]["readyReplicas"] == desired
    assert deployment["status"]["availableReplicas"] == desired

    pods = json.loads(await cluster.kubectl("get", "pods", "-l", "app.kubernetes.io/name=actions", "-o", "json"))[
        "items"
    ]
    ready = [
        pod
        for pod in pods
        if not pod["metadata"].get("deletionTimestamp")
        and any(c["type"] == "Ready" and c["status"] == "True" for c in pod["status"].get("conditions", []))
    ]
    assert len(ready) == desired
    for pod in ready:
        assert any(
            volume.get("configMap", {}).get("name") == config_map for volume in pod["spec"].get("volumes", [])
        ), pod["metadata"]["name"]

    slices = json.loads(
        await cluster.kubectl(
            "get", "endpointslices.discovery.k8s.io", "-l", "kubernetes.io/service-name=actions", "-o", "json"
        )
    )["items"]
    targets = {
        endpoint["targetRef"]["name"]
        for slice_ in slices
        for endpoint in slice_["endpoints"]
        if endpoint.get("conditions", {}).get("ready") is True
    }
    assert targets == {pod["metadata"]["name"] for pod in ready}


@asynccontextmanager
async def _roll_actions_writer(cluster: Cluster, *, policy_service: bool) -> AsyncIterator[None]:
    deployment = json.loads(await cluster.kubectl("get", "deployment/actions", "-o", "json"))
    (slot,) = [
        index
        for index, volume in enumerate(deployment["spec"]["template"]["spec"]["volumes"])
        if volume.get("configMap", {}).get("name") == "actions-settings"
        or volume.get("configMap", {}).get("name", "").startswith("actions-settings-roll-")
    ]
    original_name = deployment["spec"]["template"]["spec"]["volumes"][slot]["configMap"]["name"]
    original = json.loads(await cluster.kubectl("get", "configmap", original_name, "-o", "json"))
    settings = yaml.safe_load(original["data"]["settings.yaml"])
    settings["policy_service_workload_writer"] = policy_service
    replacement = f"actions-settings-roll-{uuid4().hex[:8]}"
    await cluster.kubectl(
        "create",
        "-f",
        "-",
        body={
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {"name": replacement},
            "immutable": True,
            "data": {**original["data"], "settings.yaml": yaml.safe_dump(settings)},
        },
    )

    async def apply(name: str, mode: bool) -> None:
        await cluster.kubectl(
            "patch",
            "deployment/actions",
            "--type=json",
            "-p",
            json.dumps(
                [{"op": "replace", "path": f"/spec/template/spec/volumes/{slot}/configMap/name", "value": name}]
            ),
        )
        await cluster.wait_for_rollout("deployment/actions")
        await _assert_actions_writer_mode(cluster, name, policy_service=mode)

    async def restore() -> None:
        original_mode = yaml.safe_load(original["data"]["settings.yaml"])["policy_service_workload_writer"]
        await apply(original_name, original_mode)
        await cluster.kubectl("delete", "configmap", replacement, "--ignore-not-found")

    try:
        await apply(replacement, policy_service)
        yield
    except BaseException as error:
        await cleanup_without_masking(error, restore)
        raise
    else:
        await restore()


async def _set_actions_registration_writes(cluster: Cluster, *, allow: bool) -> None:
    role = json.loads(await cluster.kubectl("get", "role", "actions", "-o", "json"))
    (rule,) = (
        rule for rule in role["rules"] if rule["apiGroups"] == [GROUP] and rule["resources"] == ["workloadcredentials"]
    )
    mutation = {"create", "update", "delete"}
    rule["verbs"] = [verb for verb in rule["verbs"] if verb not in mutation]
    if allow:
        rule["verbs"].extend(sorted(mutation))
    await cluster.kubectl("replace", "-f", "-", body=role)


async def _service_account_can(cluster: Cluster, account: str, verb: str, resource: str) -> str:
    process = await asyncio.create_subprocess_exec(
        *cluster.command("auth", "can-i", verb, resource, f"--as={account}"),
        stdout=asyncio.subprocess.PIPE,
        stderr=asyncio.subprocess.PIPE,
    )
    stdout, stderr = await process.communicate()
    answer = stdout.decode().strip()
    assert (process.returncode, answer) in {(0, "yes"), (1, "no")}, stderr.decode()
    return answer


async def _assert_actions_registration_writes(cluster: Cluster, *, allowed: bool) -> None:
    account = f"system:serviceaccount:{cluster.namespace}:actions"
    resource = f"workloadcredentials.{GROUP}"
    expected = "yes" if allowed else "no"
    for verb in ("create", "update", "delete"):
        assert await _service_account_can(cluster, account, verb, resource) == expected


async def _create_action_box(
    cluster: Cluster, submit: Any, identity: dict[str, str], name: str, *, policy_service: bool
) -> tuple[str, str]:
    pod_name = f"{identity['name']}-{name}"[:63].rstrip("-")
    await submit("create", {"name": name, "template": svid_box.TEMPLATE})
    try:
        await cluster.kubectl("wait", "--for=condition=Ready", f"pod/{pod_name}", "--timeout=120s")
    except RuntimeError as error:
        pod_json = await cluster.kubectl("get", "pod", pod_name, "-o", "json", "--ignore-not-found")
        events = json.loads(await cluster.kubectl("get", "events", "-o", "json"))["items"]
        diagnostics = {
            "pod_status": json.loads(pod_json).get("status") if pod_json else None,
            "events": [event for event in events if pod_name in event.get("involvedObject", {}).get("name", "")],
        }
        path = undeclared_outputs_dir() / f"action-box-{name}-readiness.json"
        path.write_text(json.dumps(diagnostics, indent=2) + "\n")
        raise RuntimeError(f"{error}; readiness details: {path}") from error
    pod = json.loads(await cluster.kubectl("get", "pod", pod_name, "-o", "json"))
    registration = json.loads(await cluster.kubectl("get", "workloadcredential", pod_name, "-o", "json"))
    pod_uid = pod["metadata"]["uid"]
    registration_uid = registration["metadata"]["uid"]
    binding = {"podUID": pod_uid}
    assert pod["metadata"]["labels"]["sandbox-actions.agentplane.allegedly.works/caller-identity"] == identity["name"]
    assert (
        pod["metadata"]["labels"]["sandbox-actions.agentplane.allegedly.works/caller-identity-uid"] == identity["uid"]
    )
    assert registration["spec"]["subject"]["identity"] == identity
    assert registration["spec"]["binding"] == binding
    assert registration["status"]["acceptedBinding"] == binding
    assert (
        registration["status"]["credentialID"]
        == pod["metadata"]["labels"]["sandbox-actions.agentplane.allegedly.works/credential"]
    )
    assert not registration["metadata"].get("ownerReferences")
    if policy_service:
        assert not pod["metadata"].get("ownerReferences")
        assert pod["metadata"]["annotations"][_ACTION_BOX_REGISTRATION_UID] == registration_uid
    else:
        (owner,) = pod["metadata"]["ownerReferences"]
        assert owner["apiVersion"] == f"{GROUP}/v1alpha1"
        assert owner["kind"] == "WorkloadCredential"
        assert owner["name"] == pod_name
        assert owner["uid"] == registration_uid
        assert owner["controller"] is True
        assert _ACTION_BOX_REGISTRATION_UID not in pod["metadata"].get("annotations", {})
    return pod_name, registration_uid


async def _assert_action_box_authenticated(submit: Any, name: str) -> None:
    script = (
        f"{CLI} egress rules --json >/dev/null && "
        "status=$(curl --silent --output /dev/null --write-out '%{http_code}' --max-time 15 "
        'http://unlisted.test/) && test "$status" = 403 && '
        "test ! -e /run/agentplane/workload-svid && "
        "test ! -e /run/agentplane/environment-runtime-tls/tls.key && printf 'authenticated\\n'"
    )
    receipt = await submit("exec", {"name": name, "script": script, "timeout_seconds": 60, "max_output_bytes": 128})
    result = receipt.execution.result.struct_value
    exit_status = result.fields["exit"].struct_value
    assert exit_status.fields["kind"].string_value == "exited"
    assert exit_status.fields["exit_code"].number_value == 0
    assert result.fields["stdout"].string_value == "authenticated\n"


async def _dispose_action_box(
    cluster: Cluster, submit: Any, box_name: str, pod_name: str, registration_uid: str
) -> None:
    pod = json.loads(await cluster.kubectl("get", "pod", pod_name, "-o", "json"))
    pod_uid = pod["metadata"]["uid"]
    async with _hold_box_delete(cluster, pod_name, pod_uid):
        # The first dispose revokes the exact registration before Kubernetes refuses Pod
        # deletion. Keep the same box process alive long enough to prove its SVID is rejected.
        await submit("dispose", {"name": box_name}, blocked_dispose=True)
        live = json.loads(await cluster.kubectl("get", "pod", pod_name, "-o", "json"))
        assert live["metadata"]["uid"] == pod_uid
        assert "deletionTimestamp" not in live["metadata"]
        assert live["status"]["phase"] == "Running"
        rows = await _registration_rows(cluster, pod_name)
        assert not rows or (len(rows) == 1 and rows[0]["uid"] == registration_uid and rows[0]["revoked"]), rows
        response = await cluster.exec(
            pod_name,
            "curl",
            "--silent",
            "--show-error",
            "--max-time",
            "15",
            "--noproxy",
            "",
            "--proxy",
            "http://127.0.0.1:3128",
            "--output",
            "/dev/null",
            "--dump-header",
            "-",
            "--write-out",
            "%{http_code}",
            "http://unlisted.test/",
            container="sandbox",
        )
        headers, _, status = response.rpartition("\n")
        assert status == "403", response
        assert any(line.lower().startswith("x-agentplane-egress: denied") for line in headers.splitlines()), response

    receipt = await submit("dispose", {"name": box_name})
    assert receipt.execution.result.struct_value.fields["existed"].bool_value
    await cluster.kubectl("wait", "--for=delete", f"pod/{pod_name}", "--timeout=60s")


async def _action_box_writer_cutover(cluster: Cluster, running: LiveWorkloadSession) -> None:
    assert (
        await _policy_sql(cluster, "SELECT phase || ':' || epoch FROM workload_registration_authority")
        == "kubernetes:1"
    )
    policy_config = json.loads(await cluster.kubectl("get", "configmap", "policy-controller-settings", "-o", "json"))
    policy_settings = yaml.safe_load(policy_config["data"]["config.yaml"])
    assert policy_settings["workload_writer_namespaces"]["actions"] == [cluster.namespace]

    async def cli(*args: str) -> str:
        return await cluster.exec(running.pod_name, CLI, "--json", *args, container=ENVIRONMENT_RUNTIME_CONTAINER)

    async def submit(
        action: str, arguments: dict[str, Any], *, blocked_dispose: bool = False
    ) -> action_service_pb2.ActionRequest:
        args = submission("sandbox", action, arguments, title=f"Exercise sandbox {action}", wait=True)
        if blocked_dispose:
            # Exit 12 is the CLI's failed-execution status. Preserve the terminal receipt on stdout.
            output = await cluster.exec(
                running.pod_name,
                "/bin/bash",
                "-c",
                '"$@"; test "$?" -eq 12',
                "action-submit",
                CLI,
                "--json",
                *args,
                container=ENVIRONMENT_RUNTIME_CONTAINER,
            )
            expected = action_service_pb2.ACTION_STATE_FAILED
        else:
            output = await cli(*args)
            expected = action_service_pb2.ACTION_STATE_SUCCEEDED
        receipt = Parse(output, action_service_pb2.ActionRequest())
        assert receipt.state == expected, output
        return receipt

    boxes: dict[str, str] = {}
    error: BaseException | None = None
    async with PolicyObjects(cluster) as policies:
        try:
            policy = Parse(await cli("actions", "policy"), action_service_pb2.CallerActionPolicy())
            identity = {"name": policy.identity.name, "uid": policy.identity.uid}
            suffix = identity["uid"].replace("-", "")[:8]
            policy_set = f"{running.sandbox_name}-writer-cutover-{suffix}"
            binding = f"{running.sandbox_name}-writer-cutover-grant-{suffix}"
            await policies.create_policy_set(
                policy_set, [{"type": "exact_actions", "actions": {"sandbox": ["create", "exec", "list", "dispose"]}}]
            )
            await policies.create_identity_binding(binding, identity_name=identity["name"], policy_sets=[policy_set])

            async def read_policy() -> action_service_pb2.CallerActionPolicy:
                return Parse(await cli("actions", "policy"), action_service_pb2.CallerActionPolicy())

            await policies.wait_for_effective_policy(
                read_policy, identity_name=identity["name"], binding_sets={binding: {policy_set}}
            )
            await _set_actions_registration_writes(cluster, allow=True)
            async with _roll_actions_writer(cluster, policy_service=False):
                await _assert_actions_registration_writes(cluster, allowed=True)
                await running.check_next_turn(
                    "after-actions-native-writer", "Read the marker after the native writer roll."
                )
                native_box = "before-writer-switch"
                native_pod, native_registration = await _create_action_box(
                    cluster, submit, identity, native_box, policy_service=False
                )
                boxes[native_box] = native_pod
                await _assert_action_box_authenticated(submit, native_box)

                async with _roll_actions_writer(cluster, policy_service=True):
                    await _set_actions_registration_writes(cluster, allow=False)
                    await _assert_actions_registration_writes(cluster, allowed=False)
                    await running.check_next_turn(
                        "after-actions-policy-writer", "Read the marker after the PolicyService writer roll."
                    )
                    await _assert_action_box_authenticated(submit, native_box)
                    await _dispose_action_box(cluster, submit, native_box, native_pod, native_registration)
                    del boxes[native_box]

                    policy_box = "through-policy-writer"
                    policy_pod, policy_registration = await _create_action_box(
                        cluster, submit, identity, policy_box, policy_service=True
                    )
                    boxes[policy_box] = policy_pod
                    await _assert_action_box_authenticated(submit, policy_box)

                    await _set_actions_registration_writes(cluster, allow=True)
                    async with _roll_actions_writer(cluster, policy_service=False):
                        await _assert_actions_registration_writes(cluster, allowed=True)
                        await running.check_next_turn(
                            "after-actions-writer-rollback", "Read the marker after rolling Actions back to native."
                        )
                        await _assert_action_box_authenticated(submit, policy_box)
                        await _dispose_action_box(cluster, submit, policy_box, policy_pod, policy_registration)
                        del boxes[policy_box]
                        listed = await submit("list", {})
                        assert not listed.execution.result.struct_value.fields["sandboxes"].list_value.values
                    await _set_actions_registration_writes(cluster, allow=False)
            await running.check_next_turn(
                "after-actions-writer-test-restore", "Read the marker after restoring the fixture's Actions settings."
            )
        except BaseException as caught:
            error = caught
            raise
        finally:

            async def cleanup() -> None:
                # All writer-mode contexts restore the fixture's PolicyService writer before this cleanup runs.
                await _set_actions_registration_writes(cluster, allow=True)
                for name, pod_name in tuple(boxes.items()):
                    await submit("dispose", {"name": name})
                    pod_json = await cluster.kubectl("get", "pod", pod_name, "-o", "json", "--ignore-not-found")
                    if pod_json and json.loads(pod_json)["metadata"].get("finalizers"):
                        await cluster.kubectl(
                            "patch", "pod", pod_name, "--type=merge", "-p", json.dumps({"metadata": {"finalizers": []}})
                        )
                await _set_actions_registration_writes(cluster, allow=False)

            await cleanup_without_masking(error, cleanup)


async def _action_box_policy_writer(cluster: Cluster, running: LiveWorkloadSession) -> None:
    """Create, authenticate with, and dispose an Actions box through the PostgreSQL writer."""
    actions_config = json.loads(await cluster.kubectl("get", "configmap", "actions-settings", "-o", "json"))
    actions_settings = yaml.safe_load(actions_config["data"]["settings.yaml"])
    assert actions_settings["policy_service_workload_writer"] is True
    policy_config = json.loads(await cluster.kubectl("get", "configmap", "policy-controller-settings", "-o", "json"))
    policy_settings = yaml.safe_load(policy_config["data"]["config.yaml"])
    assert policy_settings["workload_writer_namespaces"]["actions"] == [cluster.namespace]

    # The workload credential read and the Action Service's Pod provisioning and exec rights remain.
    action_actor = f"system:serviceaccount:{cluster.namespace}:actions"
    registration_resource = f"workloadcredentials.{GROUP}"

    async def can_i(verb: str, resource: str) -> str:
        process = await asyncio.create_subprocess_exec(
            *cluster.command("auth", "can-i", verb, resource, f"--as={action_actor}"),
            stdout=asyncio.subprocess.PIPE,
            stderr=asyncio.subprocess.PIPE,
        )
        stdout, stderr = await process.communicate()
        answer = stdout.decode().strip()
        assert (process.returncode, answer) in {(0, "yes"), (1, "no")}, stderr.decode()
        return answer

    for verb in ("create", "update", "delete"):
        assert await can_i(verb, registration_resource) == "no"
    for verb in ("get",):
        assert await can_i(verb, registration_resource) == "yes"
    for verb, resource in (
        ("create", "pods"),
        ("get", "pods"),
        ("list", "pods"),
        ("delete", "pods"),
        ("get", "pods/exec"),
        ("create", "pods/exec"),
        ("get", "podtemplates"),
        ("get", "serviceaccounts"),
        ("list", f"sandboxes.{GROUP}"),
    ):
        assert await can_i(verb, resource) == "yes"

    (requester_record,) = await _registration_rows(cluster, running.sandbox_name)
    requester_identity = requester_record["object"]["spec"]["subject"]["identity"]
    requester_name = requester_identity["name"]
    requester_uid = requester_identity["uid"]
    box = "writer-probe"
    box_pod = f"{requester_name}-{box}"[:63].rstrip("-")
    suffix = requester_uid.replace("-", "")[:8]
    policy_set = f"{running.sandbox_name}-box-writer-{suffix}"
    binding = f"{running.sandbox_name}-box-writer-grant-{suffix}"

    async def cli(*args: str) -> str:
        return await cluster.exec(running.pod_name, CLI, "--json", *args, container=ENVIRONMENT_RUNTIME_CONTAINER)

    async def submit(
        action: str, arguments: dict[str, Any], *, blocked_dispose: bool = False
    ) -> action_service_pb2.ActionRequest:
        args = submission("sandbox", action, arguments, title=f"Exercise sandbox {action}", wait=True)
        if blocked_dispose:
            # Preserve the terminal receipt on stdout. Exit 12 is the CLI's failed-execution status.
            output = await cluster.exec(
                running.pod_name,
                "/bin/bash",
                "-c",
                '"$@"; test "$?" -eq 12',
                "action-submit",
                CLI,
                "--json",
                *args,
                container=ENVIRONMENT_RUNTIME_CONTAINER,
            )
            expected = action_service_pb2.ACTION_STATE_FAILED
        else:
            output = await cli(*args)
            expected = action_service_pb2.ACTION_STATE_SUCCEEDED
        receipt = Parse(output, action_service_pb2.ActionRequest())
        assert receipt.state == expected, output
        return receipt

    async def assert_egress_refusal(reason: str) -> None:
        # The proxy answers this HTTP request even though the destination is unlisted.
        response = await cluster.exec(
            box_pod,
            "curl",
            "--silent",
            "--show-error",
            "--max-time",
            "15",
            "--noproxy",
            "",
            "--proxy",
            "http://127.0.0.1:3128",
            "--output",
            "/dev/null",
            "--dump-header",
            "-",
            "--write-out",
            "%{http_code}",
            "http://unlisted.test/",
            container="sandbox",
        )
        headers, _, status = response.rpartition("\n")
        assert status == "403", response
        assert f"x-agentplane-egress: denied; reason={reason}" in headers.lower().splitlines(), response

    disposed = False
    error: BaseException | None = None
    async with PolicyObjects(cluster) as policies:
        try:
            await policies.create_policy_set(
                policy_set, [{"type": "exact_actions", "actions": {"sandbox": ["create", "exec", "list", "dispose"]}}]
            )
            await policies.create_identity_binding(binding, identity_name=requester_name, policy_sets=[policy_set])

            async def read_policy() -> action_service_pb2.CallerActionPolicy:
                return Parse(await cli("actions", "policy"), action_service_pb2.CallerActionPolicy())

            await policies.wait_for_effective_policy(
                read_policy, identity_name=requester_name, binding_sets={binding: {policy_set}}
            )
            policy = await read_policy()
            assert policy.identity.uid == requester_uid

            await submit("create", {"name": box, "template": svid_box.TEMPLATE})
            try:
                await cluster.kubectl("wait", "--for=condition=Ready", f"pod/{box_pod}", "--timeout=120s")
            except RuntimeError as wait_error:
                pod_json = await cluster.kubectl("get", "pod", box_pod, "-o", "json", "--ignore-not-found")
                events = json.loads(await cluster.kubectl("get", "events", "-o", "json"))["items"]
                diagnostics = {
                    "pod_status": json.loads(pod_json).get("status") if pod_json else None,
                    "events": [event for event in events if box_pod in event.get("involvedObject", {}).get("name", "")],
                }
                path = undeclared_outputs_dir() / "action-box-readiness.json"
                path.write_text(json.dumps(diagnostics, indent=2) + "\n")
                raise RuntimeError(f"{wait_error}; readiness details: {path}") from wait_error
            pod = json.loads(await cluster.kubectl("get", "pod", box_pod, "-o", "json"))
            pod_uid = pod["metadata"]["uid"]
            registration_uid = pod["metadata"]["annotations"][_ACTION_BOX_REGISTRATION_UID]

            async def read_registration() -> dict[str, Any]:
                (current,) = await _registration_rows(cluster, box_pod)
                assert current["uid"] == registration_uid
                assert not current["revoked"]
                return current

            # Pod readiness can precede the issuer's acknowledgement of the exact binding.
            registration: dict[str, Any] = await AsyncRetrying(
                stop=stop_after_delay(30),
                wait=wait_fixed(0.25),
                retry=retry_if_result(lambda row: "acceptedBinding" not in row["object"].get("status", {})),
            )(read_registration)
            record = registration["object"]
            record_spec = record["spec"]
            binding_spec = {"podUID": pod_uid}
            assert record_spec["subject"]["identity"] == requester_identity
            assert record["metadata"]["name"] == box_pod
            assert record_spec["binding"] == binding_spec
            assert record["status"]["acceptedBinding"] == binding_spec
            assert record["status"]["uri"] in registration["issued_uris"]
            # This PolicyService record has no native object for Kubernetes garbage collection to follow.
            assert not pod["metadata"].get("ownerReferences")

            # The SVID is available to the egress sidecar only. The box uses it for an authenticated
            # Egress rules read without printing credentials.
            script = (
                f"{CLI} egress rules --json >/dev/null && "
                "test ! -e /run/agentplane/workload-svid && "
                "test ! -e /run/agentplane/environment-runtime-tls/tls.key && printf 'authenticated\\n'"
            )
            executed = await submit(
                "exec", {"name": box, "script": script, "timeout_seconds": 60, "max_output_bytes": 128}
            )
            result = executed.execution.result.struct_value
            exit_status = result.fields["exit"].struct_value
            assert exit_status.fields["kind"].string_value == "exited"
            assert exit_status.fields["exit_code"].number_value == 0
            assert result.fields["stdout"].string_value == "authenticated\n"
            await assert_egress_refusal("no-rule")

            async with _hold_box_delete(cluster, box_pod, pod_uid):
                await submit("dispose", {"name": box}, blocked_dispose=True)
                live = json.loads(await cluster.kubectl("get", "pod", box_pod, "-o", "json"))
                assert live["metadata"]["uid"] == pod_uid
                assert "deletionTimestamp" not in live["metadata"]
                assert live["metadata"]["annotations"][_ACTION_BOX_REGISTRATION_UID] == registration["uid"]
                assert live["status"]["phase"] == "Running"
                (revoked,) = await _registration_rows(cluster, box_pod)
                assert revoked["uid"] == registration["uid"]
                assert revoked["revoked"]
                assert revoked["issued_uris"] == registration["issued_uris"]
                # This is the same live box and credential. A sidecar or transport failure has no central denial header.
                await assert_egress_refusal("token-rejected")

            disposed_receipt = await submit("dispose", {"name": box})
            assert disposed_receipt.execution.result.struct_value.fields["existed"].bool_value
            disposed = True
            await cluster.kubectl("wait", "--for=delete", f"pod/{box_pod}", "--timeout=60s")

            # The requester remains valid after disposing its box and can still use the Action API.
            listed = await submit("list", {})
            assert not listed.execution.result.struct_value.fields["sandboxes"].list_value.values
        except BaseException as caught:
            error = caught
            raise
        finally:

            async def cleanup() -> None:
                if not disposed:
                    await submit("dispose", {"name": box})

            await cleanup_without_masking(error, cleanup)


async def _issued_artifacts(cluster: Cluster, registration_uid: str, kind: str) -> list[dict[str, Any]]:
    # Return metadata only for Secrets; never surface fixture key data.
    output = await cluster.kubectl(
        "get", kind, "-l", f"{_REGISTRATION_UID}={registration_uid}", "-o", "jsonpath-as-json={.items[*].metadata}"
    )
    metadata = json.loads(output) if output else []
    assert isinstance(metadata, list)
    return metadata


async def _certificate_requests(cluster: Cluster, certificate_uid: str) -> list[dict[str, Any]]:
    requests = json.loads(await cluster.kubectl("get", "certificaterequests.cert-manager.io", "-o", "json"))["items"]
    return [
        request
        for request in requests
        if any(owner["uid"] == certificate_uid for owner in request["metadata"].get("ownerReferences", []))
    ]


async def _interrupt_issuance(cluster: Cluster, create: Sandboxes, sandbox_name: str) -> None:
    async with asyncio.TaskGroup() as tasks, _hold_tls_secret(cluster, sandbox_name):
        creating = tasks.create_task(create(sandbox_name))
        async for attempt in AsyncRetrying(
            stop=stop_after_delay(100), wait=wait_fixed(1), retry=retry_if_exception_type(AssertionError), reraise=True
        ):
            with attempt:
                rows = await _registration_rows(cluster, sandbox_name)
                assert len(rows) == 1, "waiting for the PostgreSQL registration"
                (pending,) = rows
                status = pending["object"].get("status", {})
                assert status.get("credentialID"), "waiting for the leader to commit the credential ID"
                uid = pending["uid"]
                secret_name = status["secretName"]
                uri = f"spiffe://agentplane/{cluster.namespace}/{sandbox_name}/{status['credentialID']}"
                assert pending["issued_uris"] == [uri]
                assert status["uri"] == uri
                objects = await _issued_artifacts(cluster, uid, "certificates.cert-manager.io")
                assert len(objects) == 1, "waiting for the Certificate"
                (certificate,) = objects
                requests = await _certificate_requests(cluster, certificate["uid"])
                assert len(requests) == 1, "waiting for the CertificateRequest"
                assert _ready(requests[0].get("status", {})), "waiting for the request to be signed"
                request_uid = requests[0]["metadata"]["uid"]

        # The old leader has committed its write and cert-manager has signed it. Nothing
        # can publish the workload's TLS Secret while the gate is active.
        async def assert_pending() -> None:
            (current,) = await _registration_rows(cluster, sandbox_name)
            assert current["uid"] == uid
            assert not current["revoked"]
            assert current["issued_uris"] == [uri]
            status = current["object"]["status"]
            assert status["uri"] == uri
            assert status["secretName"] == secret_name
            assert not _ready(status)
            assert not status.get("acceptedBinding")
            assert not await _issued_artifacts(cluster, uid, "secrets")
            assert await cluster.kubectl("get", "secret", secret_name, "--ignore-not-found") == ""
            (same_certificate,) = await _issued_artifacts(cluster, uid, "certificates.cert-manager.io")
            assert same_certificate["uid"] == certificate["uid"]
            (request,) = await _certificate_requests(cluster, certificate["uid"])
            assert request["metadata"]["uid"] == request_uid
            assert _ready(request["status"])
            assert not creating.done()

        await assert_pending()
        await _roll_policy_leader(cluster)
        await assert_pending()

    # The gate has been removed and only the successor can observe issuance and accept the Pod.
    view = creating.result()
    pod = view.kubernetes_diagnostics.pod
    (issued,) = await _registration_rows(cluster, sandbox_name)
    assert issued["uid"] == uid
    assert not issued["revoked"]
    assert issued["issued_uris"] == [uri]
    record = issued["object"]
    assert record["status"]["uri"] == uri
    assert record["status"]["secretName"] == secret_name
    assert _ready(record["status"])
    assert record["status"]["acceptedBinding"] == record["spec"]["binding"] == {"podUID": pod.uid}
    assert record["spec"]["pod"] == {"name": pod.name, "uid": pod.uid}
    assert [owner["uid"] for owner in record["metadata"]["ownerReferences"]] == [view.target.uid]
    (completed,) = await _issued_artifacts(cluster, uid, "certificates.cert-manager.io")
    assert completed["uid"] == certificate["uid"]
    assert completed["name"] == secret_name
    assert not completed.get("ownerReferences")
    assert completed["annotations"][_OWNER_MARK] == uid
    (request,) = await _certificate_requests(cluster, certificate["uid"])
    assert request["metadata"]["uid"] == request_uid
    assert _ready(request["status"])
    (secret,) = await _issued_artifacts(cluster, uid, "secrets")
    assert secret["name"] == secret_name
    assert secret["annotations"]["cert-manager.io/certificate-name"] == secret_name
    assert secret["labels"][_CERTIFICATE_CREDENTIAL] == record["status"]["credentialID"] == status["credentialID"]
    await _assert_new_issuance(cluster, sandbox_name, pod.name)
    (undeclared_outputs_dir() / "interrupted-workload-issuance.json").write_text(
        json.dumps(
            {
                "registration_uid": uid,
                "credential_uri": uri,
                "certificate_uid": certificate["uid"],
                "certificate_request_uid": request_uid,
                "secret_uid": secret["uid"],
                "pod_uid": pod.uid,
            },
            indent=2,
        )
        + "\n"
    )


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


async def _capture_turn_logs(cluster: Cluster, pod_name: str) -> None:
    output = undeclared_outputs_dir() / "workload-registration-handoff"
    output.mkdir(parents=True, exist_ok=True)
    targets = {
        "environment-runtime": (f"pod/{pod_name}", "-c", ENVIRONMENT_RUNTIME_CONTAINER),
        "history-service": ("deployment/history-service",),
        "environments": ("deployment/environments",),
        "policy-controller": ("deployment/policy-controller",),
        "sessions": ("deployment/sessions",),
    }
    for name, target in targets.items():
        try:
            log = await cluster.kubectl("logs", *target, "--tail=60", timeout_s=5)
        except (RuntimeError, TimeoutError) as error:
            log = f"Could not retrieve {target[0]} logs: {error}"
        (output / f"{name}.log").write_text(log + "\n")


@pytest.mark.scripted_model
async def test_completed_turns_across_registration_handoff(cluster: Cluster, scripted: ScriptedUpstream) -> None:
    # Capture the old leader before the Sandbox requests its first native credential.
    legacy_leader = await _policy_leader(cluster)
    # The Sandbox controller cleans up the Pod. The imported registration still references
    # its Identity in PostgreSQL, so the cold fixture disposes of both at stack teardown.
    async with (
        native_platform_clients(cluster) as platform,
        native_sandbox_scope(cluster, platform, retain_identities=True) as create,
        AsyncExitStack() as fence_scope,
        live_workload_session(
            cluster,
            platform,
            create,
            scripted,
            sandbox_prefix="systest-registration",
            reconnect_egress=True,
            reconnect_environment=True,
        ) as running,
    ):
        sandbox_name = running.sandbox_name
        next_turn = running.check_next_turn
        registration = json.loads(await cluster.kubectl("get", "workloadcredential", sandbox_name, "-o", "json"))
        pod_name = registration["spec"]["pod"]["name"]
        secret_name = registration["status"]["secretName"]
        original_credential = await _secret_certificate(cluster, secret_name)
        assert registration["status"]["acceptedBinding"] == registration["spec"]["binding"]
        assert _ready(registration["status"])

        # Exercise the real Action lifecycle while PolicyService still stores registrations in Kubernetes. This is
        # deliberately before the later PostgreSQL handoff in this fixture.
        await _action_box_writer_cutover(cluster, running)

        # The existing Session starts on the direct writer. Deny direct writes after the
        # rollout so the new Sandbox's lifecycle proves the scoped PolicyService path.
        await _roll_registration_writer(cluster, policy_service=True)
        await _set_direct_registration_writes(cluster, allow=False)
        async with native_platform_clients(cluster) as rpc_platform:
            await _assert_native_registration_lifecycle(cluster, rpc_platform, "systest-registration-rpc")
        await next_turn("after-writer-switch", "Read the marker after the Sandbox writer switches to PolicyService.")

        await _set_direct_registration_writes(cluster, allow=True)
        await _roll_registration_writer(cluster, policy_service=False)
        await _set_policy_registration_writes(cluster, allow=False)
        async with native_platform_clients(cluster) as direct_platform:
            await _assert_native_registration_lifecycle(cluster, direct_platform, "systest-registration-rollback")
        await next_turn("after-writer-rollback", "Read the marker after the Sandbox writer returns to Kubernetes.")

        await _set_policy_registration_writes(cluster, allow=True)
        await _roll_registration_writer(cluster, policy_service=True)
        await _set_direct_registration_writes(cluster, allow=False)
        current_platform = await fence_scope.enter_async_context(native_platform_clients(cluster))
        create_after_roll = await fence_scope.enter_async_context(
            native_sandbox_scope(cluster, current_platform, retain_identities=True)
        )
        still_native = json.loads(await cluster.kubectl("get", "workloadcredential", sandbox_name, "-o", "json"))
        assert still_native["metadata"]["uid"] == registration["metadata"]["uid"]
        assert still_native["status"]["credentialID"] == registration["status"]["credentialID"]
        await _drain_native_issuer(cluster, legacy_leader)
        assert await _secret_certificate(cluster, secret_name) == original_credential
        await _fresh_egress_connect(cluster, pod_name, original_credential[1])
        await next_turn(
            "after-native-issuer-drain", "Read the marker after the compatible Policy Controller takes over."
        )
        await fence_scope.enter_async_context(_registration_write_fence(cluster, sandbox_name))
        await _handoff_workload_registration(cluster, sandbox_name)
        assert await _secret_certificate(cluster, secret_name) == original_credential
        await _fresh_egress_connect(cluster, pod_name, original_credential[1])
        await _action_box_policy_writer(cluster, running)
        await next_turn("after-registration-handoff", "Read the marker after the registration database handoff.")
        certificate_uid = await _transfer_owner_and_remove_native(
            cluster, sandbox_name, registration["metadata"]["uid"], secret_name
        )
        assert await _secret_certificate(cluster, secret_name) == original_credential
        await _fresh_egress_connect(cluster, pod_name, original_credential[1])
        new_sandbox = await create_after_roll(f"{sandbox_name}-new")
        await _assert_new_issuance(cluster, new_sandbox.target.name, new_sandbox.kubernetes_diagnostics.pod.name)
        try:
            await _interrupt_issuance(cluster, create_after_roll, f"{sandbox_name}-during-roll")
            replacement_probe = await create_after_roll(f"{sandbox_name}-after-roll")
            await _assert_new_issuance(
                cluster, replacement_probe.target.name, replacement_probe.kubernetes_diagnostics.pod.name
            )
            assert await _secret_certificate(cluster, secret_name) == original_credential
            await _fresh_egress_connect(cluster, pod_name, original_credential[1])
            await next_turn("after-policy-leader-roll", "Read the marker after the Policy Controller leader changes.")
        except Exception as error:
            await cleanup_without_masking(error, lambda: _capture_turn_logs(cluster, pod_name))
            raise
        renewed = await _renew_in_place(cluster, pod_name, secret_name)
        detached = json.loads(await cluster.kubectl("get", "certificate.cert-manager.io", secret_name, "-o", "json"))
        assert detached["metadata"]["uid"] == certificate_uid
        assert not detached["metadata"].get("ownerReferences")
        assert detached["metadata"]["annotations"][_OWNER_MARK] == registration["metadata"]["uid"]
        assert await cluster.kubectl("get", "workloadcredential", sandbox_name, "--ignore-not-found") == ""
        await _fresh_egress_connect(cluster, pod_name, renewed)
        try:
            await next_turn("after-certificate-renewal", "Read the marker after the workload certificate renews.")
        except Exception as error:
            await cleanup_without_masking(error, lambda: _capture_turn_logs(cluster, pod_name))
            raise


if __name__ == "__main__":
    pytest_bazel.main()
