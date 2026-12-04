"""Roll workload readers with a running fixture Sandbox and Session."""

import json
from collections.abc import AsyncIterator, Awaitable, Callable
from contextlib import asynccontextmanager
from uuid import uuid4

import yaml
from google.protobuf.json_format import Parse
from tenacity import AsyncRetrying, retry_if_exception_type, retry_if_result, stop_after_delay, wait_fixed

from agentplane.action_service.api.contracts import action_service_pb2
from agentplane.crd_group import GROUP
from agentplane.net.peertls.config import ACTIONS_URI, HISTORY_SERVICE_URI, LLM_INGRESS_URI, NOTIFICATIONS_URI
from agentplane.system_tests.deployment import svid_box
from agentplane.system_tests.driver.action_cli import CLI, submission
from agentplane.system_tests.driver.cleanup_diagnostics import cleanup_without_masking
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.native_platform import NativePlatformClients
from agentplane.system_tests.driver.policy_objects import PolicyObjects
from agentplane.system_tests.driver.sandbox import ENVIRONMENT_RUNTIME_CONTAINER, Sandboxes
from agentplane.system_tests.driver.scripted_upstream import ScriptedUpstream
from agentplane.system_tests.scenarios.workload_session import LiveWorkloadSession, live_workload_session

_POLICY_CONTROLLER = "deployment/policy-controller"


async def _policy_pods(cluster: Cluster) -> set[str]:
    pods = json.loads(
        await cluster.kubectl("get", "pods", "-l", "app.kubernetes.io/name=policy-controller", "-o", "json")
    )
    return {pod["metadata"]["uid"] for pod in pods["items"] if not pod["metadata"].get("deletionTimestamp")}


@asynccontextmanager
async def _overlapping_policy_replicas(cluster: Cluster) -> AsyncIterator[Callable[[], Awaitable[None]]]:
    original = json.loads(await cluster.kubectl("get", _POLICY_CONTROLLER, "-o", "json"))["spec"]

    async def apply(replicas: int, strategy: dict[str, object]) -> None:
        await cluster.kubectl(
            "patch",
            _POLICY_CONTROLLER,
            "--type=json",
            "-p",
            json.dumps(
                [
                    {"op": "replace", "path": "/spec/replicas", "value": replicas},
                    {"op": "replace", "path": "/spec/strategy", "value": strategy},
                ]
            ),
        )
        await cluster.wait_for_rollout(_POLICY_CONTROLLER)

    async def restore() -> None:
        await apply(original["replicas"], original["strategy"])

    try:
        await apply(2, {"type": "RollingUpdate", "rollingUpdate": {"maxUnavailable": 0, "maxSurge": 1}})
        yield restore
    except BaseException as error:
        await cleanup_without_masking(error, restore)
        raise
    else:
        await restore()


@asynccontextmanager
async def _roll_settings(
    cluster: Cluster,
    deployment: str,
    config_map: str,
    filename: str,
    updates: dict[str, object],
    *,
    remove: set[str] | None = None,
    watch_overlap: bool = False,
) -> AsyncIterator[str]:
    resource = f"deployment/{deployment}"
    original = json.loads(await cluster.kubectl("get", "configmap", config_map, "-o", "json"))
    settings = yaml.safe_load(original["data"][filename])
    overlapping = settings.keys() & updates.keys()
    assert overlapping <= {"workload_reader_namespaces"}, "only workload-reader scopes may extend fixture defaults"
    removed = remove or set()
    assert not (removed & updates.keys()), "a setting cannot be updated and removed in the same rollout"
    replacement_settings = settings | updates
    if "workload_reader_namespaces" in updates:
        replacement_settings["workload_reader_namespaces"] = (
            settings.get("workload_reader_namespaces", {}) | updates["workload_reader_namespaces"]
        )
    for key in removed:
        replacement_settings.pop(key, None)
    volumes = json.loads(await cluster.kubectl("get", resource, "-o", "json"))["spec"]["template"]["spec"]["volumes"]
    (slot,) = [i for i, volume in enumerate(volumes) if volume.get("configMap", {}).get("name") == config_map]
    # Each replacement must start with these settings. An in-place ConfigMap edit could leave the
    # kubelet serving its cached version while a replacement starts.
    replacement = f"{config_map}-roll-{uuid4().hex[:8]}"
    await cluster.kubectl(
        "create",
        "-f",
        "-",
        body={
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {"name": replacement},
            "immutable": True,
            "data": {**original["data"], filename: yaml.safe_dump(replacement_settings)},
        },
    )

    async def apply(name: str) -> None:
        await cluster.kubectl(
            "patch",
            resource,
            "--type=json",
            "-p",
            json.dumps(
                [{"op": "replace", "path": f"/spec/template/spec/volumes/{slot}/configMap/name", "value": name}]
            ),
        )
        if watch_overlap:
            await _wait_for_ready_overlap(cluster, deployment, config_map, replacement)
        await cluster.wait_for_rollout(resource)

    async def restore() -> None:
        await apply(config_map)
        await cluster.kubectl("delete", "configmap", replacement)

    try:
        await apply(replacement)
        yield replacement
    except BaseException as error:
        await cleanup_without_masking(error, restore)
        raise
    else:
        await restore()


@asynccontextmanager
async def _hold_dispatcher_overlap(cluster: Cluster) -> AsyncIterator[None]:
    resource = "deployment/sessions"
    spec = json.loads(await cluster.kubectl("get", resource, "-o", "json"))["spec"]
    original = spec.get("minReadySeconds")

    async def patch(seconds: int | None) -> None:
        await cluster.kubectl(
            "patch", resource, "--type=merge", "-p", json.dumps({"spec": {"minReadySeconds": seconds}})
        )

    await patch(5)
    try:
        yield
    except BaseException as error:
        await cleanup_without_masking(error, lambda: patch(original))
        raise
    else:
        await patch(original)


async def _wait_for_ready_overlap(cluster: Cluster, deployment: str, original: str, replacement: str) -> None:
    async for attempt in AsyncRetrying(
        retry=retry_if_exception_type(AssertionError), wait=wait_fixed(0.25), stop=stop_after_delay(90), reraise=True
    ):
        with attempt:
            pods = json.loads(
                await cluster.kubectl("get", "pods", "-l", f"app.kubernetes.io/name={deployment}", "-o", "json")
            )
            mounted = {
                volume.get("configMap", {}).get("name")
                for pod in pods["items"]
                if not pod["metadata"].get("deletionTimestamp")
                and any(c["type"] == "Ready" and c["status"] == "True" for c in pod["status"].get("conditions", []))
                for volume in pod["spec"]["volumes"]
            }
            assert {original, replacement} <= mounted, "old and new settings did not overlap on Ready Pods"


async def _wait_for_service_account_get(
    cluster: Cluster, account: str, group: str, resource: str, *, expected: bool
) -> None:
    namespace = cluster.namespace

    async def allowed() -> bool:
        response = json.loads(
            await cluster.kubectl(
                "create",
                "--raw",
                "/apis/authorization.k8s.io/v1/subjectaccessreviews",
                "-f",
                "-",
                body={
                    "apiVersion": "authorization.k8s.io/v1",
                    "kind": "SubjectAccessReview",
                    "spec": {
                        "user": f"system:serviceaccount:{namespace}:{account}",
                        "groups": [
                            "system:authenticated",
                            "system:serviceaccounts",
                            f"system:serviceaccounts:{namespace}",
                        ],
                        "resourceAttributes": {
                            "namespace": namespace,
                            "group": group,
                            "resource": resource,
                            "verb": "get",
                        },
                    },
                },
            )
        )
        assert not response["status"].get("evaluationError"), response["status"]
        return bool(response["status"]["allowed"])

    await AsyncRetrying(
        retry=retry_if_result(lambda result: result != expected), stop=stop_after_delay(10), wait=wait_fixed(0.25)
    )(allowed)


@asynccontextmanager
async def _without_direct_registration_read(cluster: Cluster, role: str) -> AsyncIterator[None]:
    original_rules = json.loads(await cluster.kubectl("get", role, "-o", "json"))["rules"]
    registration_rule = {"apiGroups": [GROUP], "resources": ["workloadcredentials"], "verbs": ["get"]}
    assert original_rules.count(registration_rule) == 1
    remaining_rules = [rule for rule in original_rules if rule != registration_rule]

    async def apply(rules: list[dict[str, object]]) -> None:
        await cluster.kubectl("patch", role, "--type=merge", "-p", json.dumps({"rules": rules}))

    async def restore() -> None:
        await apply(original_rules)

    try:
        await apply(remaining_rules)
        yield
    except BaseException as error:
        await cleanup_without_masking(error, restore)
        raise
    else:
        await restore()


async def _assert_direct_registration_read_absent(cluster: Cluster, role: str) -> None:
    rules = json.loads(await cluster.kubectl("get", role, "-o", "json"))["rules"]
    registration_rule = {"apiGroups": [GROUP], "resources": ["workloadcredentials"], "verbs": ["get"]}
    assert registration_rule not in rules


@asynccontextmanager
async def _without_notifications_direct_reads(cluster: Cluster) -> AsyncIterator[None]:
    binding_json = await cluster.kubectl("get", "rolebinding/notifications", "--ignore-not-found", "-o", "json")
    namespace = cluster.namespace

    async def check_access(expected: bool) -> None:
        for group, resource in ((GROUP, "workloadcredentials"), ("", "serviceaccounts")):
            await _wait_for_service_account_get(cluster, "notifications", group, resource, expected=expected)

    if not binding_json:
        # Current manifests have retired both reader resources. Keep proving the service account
        # lacks the registration grant before and after the authenticated subscription call.
        assert not await cluster.kubectl("get", "role/notifications", "--ignore-not-found", "-o", "name")
        await check_access(False)
        yield
        await check_access(False)
        return

    binding = json.loads(binding_json)

    async def restore() -> None:
        await cluster.kubectl(
            "apply",
            "-f",
            "-",
            body={**binding, "metadata": {"name": binding["metadata"]["name"], "namespace": namespace}},
        )
        await check_access(True)

    await check_access(True)
    try:
        await cluster.kubectl("delete", "rolebinding/notifications")
        await check_access(False)
        yield
    except BaseException as error:
        await cleanup_without_masking(error, restore)
        raise
    else:
        await restore()


async def _subscription_probe(cluster: Cluster, running: LiveWorkloadSession) -> Callable[[], Awaitable[None]]:
    runtime = (running.pod_name, "-c", ENVIRONMENT_RUNTIME_CONTAINER, "--", CLI, "--json")
    # The fixture exposes the orchestration catalog. The subscription only needs an owned request.
    action = json.loads(
        await cluster.kubectl(
            "exec",
            *runtime,
            *submission("orchestration_v1", "list_launch_presets", {}, title="List launch presets", wait=False),
        )
    )
    request_id = action["id"]
    session_id = str(running.session_id)
    subscription_key = str(uuid4())
    subscription = json.loads(
        await cluster.kubectl(
            "exec",
            "-i",
            *runtime,
            "notifications",
            "subscribe",
            "create",
            "--request-file",
            "-",
            body={
                "sessionId": session_id,
                "idempotencyKey": subscription_key,
                # Start beyond the Action's events so the scripted Session receives no deliveries.
                "source": {"actions": {"requestId": request_id, "afterSequence": 2**31 - 1}},
            },
        )
    )
    subscription_id = subscription["id"]

    async def check() -> None:
        current = json.loads(await cluster.kubectl("exec", *runtime, "notifications", "subscription", subscription_id))
        assert current["id"] == subscription_id
        assert current["sessionId"] == session_id
        assert current["source"]["actions"]["requestId"] == request_id
        assert current["idempotencyKey"] == subscription_key
        assert not current["cancelled"]

    return check


async def _check_actions_workload(cluster: Cluster, running: LiveWorkloadSession, identity_name: str) -> None:
    async def cli(*args: str) -> str:
        return await cluster.exec(running.pod_name, CLI, "--json", *args, container=ENVIRONMENT_RUNTIME_CONTAINER)

    async def read_policy() -> action_service_pb2.CallerActionPolicy:
        return Parse(await cli("actions", "policy"), action_service_pb2.CallerActionPolicy())

    async def submit(group: str, action: str, arguments: dict[str, str]) -> action_service_pb2.ActionRequest:
        receipt = Parse(
            await cli(*submission(group, action, arguments, title=f"Exercise {group}/{action}", wait=True)),
            action_service_pb2.ActionRequest(),
        )
        assert receipt.state == action_service_pb2.ACTION_STATE_SUCCEEDED, receipt
        assert receipt.decision.WhichOneof("decider") == "policy"
        return receipt

    async with PolicyObjects(cluster) as policies:
        name = f"{running.sandbox_name}-actions"
        await policies.create_policy_set(
            name,
            [
                {
                    "type": "exact_actions",
                    "actions": {"orchestration_v1": ["list_launch_presets"], "sandbox": ["create", "get", "dispose"]},
                }
            ],
        )
        await policies.create_identity_binding(name, identity_name=identity_name, policy_sets=[name])
        await policies.wait_for_effective_policy(read_policy, identity_name=identity_name, binding_sets={name: {name}})
        result = await submit("orchestration_v1", "list_launch_presets", {})
        assert name in {binding.name for binding in result.decision.policy.evidence.bindings}
        box = {"name": f"rbac-{uuid4().hex[:8]}"}

        async def dispose() -> None:
            result = await submit("sandbox", "dispose", box)
            assert result.execution.result.struct_value.fields["existed"].bool_value

        try:
            await submit("sandbox", "create", {**box, "template": svid_box.TEMPLATE})
            await submit("sandbox", "get", box)
        except BaseException as error:
            await cleanup_without_masking(error, dispose)
            raise
        else:
            await dispose()


async def live_session_continues_after_the_reader_roll(
    cluster: Cluster, platform: NativePlatformClients, create: Sandboxes, scripted: ScriptedUpstream
) -> None:
    # Check the direct grant before creating the Sandbox used by the continuity checks below.
    await _wait_for_service_account_get(cluster, "egress", GROUP, "workloadcredentials", expected=False)
    await _wait_for_service_account_get(cluster, "egress", "", "serviceaccounts", expected=True)
    async with (
        live_workload_session(
            cluster,
            platform,
            create,
            scripted,
            sandbox_prefix="systest-workload-reader",
            reconnect_egress=True,
            reconnect_history=True,
            reconnect_dispatcher=True,
            probe_environment=True,
        ) as running,
        _overlapping_policy_replicas(cluster) as restore_policy_replicas,
    ):
        check_next_turn = running.check_next_turn

        async def credential_id() -> str:
            return await cluster.kubectl(
                "get", "workloadcredential", running.sandbox_name, "-o", "jsonpath={.status.credentialID}"
            )

        original_credential_id = await credential_id()
        assert original_credential_id
        await _wait_for_service_account_get(cluster, "sessions", GROUP, "workloadcredentials", expected=False)
        await _wait_for_service_account_get(cluster, "sessions", "", "serviceaccounts", expected=True)
        check_subscription = await _subscription_probe(cluster, running)
        await check_subscription()
        # Roll PolicyService with the Session already running. Keep the baseline grants for the
        # PolicyService-only readers and stage grants for the receivers that still need a switch.
        previous_policy_pods = await _policy_pods(cluster)
        assert len(previous_policy_pods) == 2
        choose_policy: dict[str, object] = {"resolve_workloads_via_policy_service": True}
        async with _roll_settings(
            cluster,
            "policy-controller",
            "policy-controller-settings",
            "config.yaml",
            {
                "workload_reader_namespaces": {
                    ACTIONS_URI: [cluster.namespace],
                    HISTORY_SERVICE_URI: [cluster.namespace],
                    LLM_INGRESS_URI: [cluster.namespace],
                    NOTIFICATIONS_URI: [cluster.namespace],
                }
            },
        ):
            replacements = await _policy_pods(cluster)
            assert len(replacements) == 2
            assert previous_policy_pods.isdisjoint(replacements)
            assert await credential_id() == original_credential_id
            # The RBE kernel lacks the iptables statistic extension k3s uses for multiple
            # Service endpoints. Restore the fixture replica count before probing traffic
            # through the stable Service address.
            await restore_policy_replicas()
            await check_next_turn("after-policy-roll", "Read the marker after the PolicyService rollout.")
            # Replace and restore the Dispatcher Pod template with selector-free settings.
            async with (
                _hold_dispatcher_overlap(cluster),
                _roll_settings(cluster, "sessions", "sessions-settings", "settings.yaml", {}, watch_overlap=True),
            ):
                assert await credential_id() == original_credential_id
                await check_next_turn("after-dispatcher-roll", "Read the marker after the Dispatcher rollout.")
            assert await credential_id() == original_credential_id
            await check_next_turn(
                "after-dispatcher-rollback", "Read the marker after restoring the Dispatcher Pod template."
            )

            # Replace and restore the Environments Pod template with selector-free settings.
            async with _roll_settings(cluster, "environments", "environments-settings", "config.yaml", {}):
                assert await credential_id() == original_credential_id
                await _wait_for_service_account_get(
                    cluster, "environments", GROUP, "workloadcredentials", expected=True
                )
                await check_next_turn(
                    "after-environment-settings-roll", "Read the marker after the Environments rollout."
                )
            assert await credential_id() == original_credential_id
            await check_next_turn(
                "after-environment-settings-restore", "Read the marker after restoring the Environments Pod template."
            )

            # Roll Actions with its normal settings and verify fresh admissions through PolicyService
            # while its former direct registration grant is absent.
            async with _roll_settings(cluster, "actions", "actions-settings", "settings.yaml", {}):
                await _assert_direct_registration_read_absent(cluster, "role/actions")
                assert await credential_id() == original_credential_id
                rules = json.loads(
                    await cluster.exec(
                        running.pod_name, CLI, "--json", "egress", "rules", container=ENVIRONMENT_RUNTIME_CONTAINER
                    )
                )
                await _check_actions_workload(cluster, running, rules["identity"]["name"])
                await check_next_turn("after-actions-rbac", "Read the marker after Actions RBAC cleanup.")
            assert await credential_id() == original_credential_id
            await check_next_turn(
                "after-actions-settings-rollback", "Read the marker after restoring the Actions settings."
            )
            # Notifications always uses PolicyService and its current decoder rejects the retired
            # selector. Roll a fresh Pod with the selector-free settings while checking that its
            # authenticated subscription call works without the former direct-reader grant.
            async with (
                _roll_settings(cluster, "notifications", "notifications-settings", "settings.yaml", {}),
                _without_notifications_direct_reads(cluster),
            ):
                assert await credential_id() == original_credential_id
                await check_subscription()
                await check_next_turn("after-notifications-rbac", "Read the marker after Notifications RBAC cleanup.")
            await check_subscription()
            # The current History image always uses PolicyService; keep the old selector setting only so
            # this fixture can check rollout and recovery against the previous image's configuration.
            async with _roll_settings(
                cluster, "history-service", "history-service-config", "config.yaml", choose_policy
            ):
                assert await credential_id() == original_credential_id
                await check_next_turn("after-history-reader-roll", "Read the marker after the History reader rollout.")
                # Restore the direct GET grant before restoring the previous image's selector setting.
                async with _without_direct_registration_read(cluster, "role/history-service-service-accounts"):
                    await check_next_turn("after-history-rbac", "Read the marker after History RBAC cleanup.")
            await check_next_turn(
                "after-history-rollback", "Read the marker after restoring the previous History settings."
            )
            # Replace and restore the Egress Pod template with selector-free settings.
            async with _roll_settings(cluster, "egress", "egress-go-settings", "settings.yaml", {}):
                assert await credential_id() == original_credential_id
                await check_next_turn("after-egress-settings-roll", "Read the marker after the Egress rollout.")
            assert await credential_id() == original_credential_id
            await check_next_turn(
                "after-egress-settings-restore", "Read the marker after restoring the Egress Pod template."
            )
            await _wait_for_service_account_get(cluster, "egress", GROUP, "workloadcredentials", expected=False)
            # Exercise an old selector-bearing settings file, then the generated selector-free
            # file on a replacement ingress Pod. The actual Session call verifies workload
            # authentication still resolves through the scoped PolicyService grant.
            async with _roll_settings(
                cluster,
                "llm-ingress",
                "llm-ingress-settings",
                "settings.yaml",
                {"resolve_workloads_via_policy_service": True},
            ) as legacy_settings:
                await _assert_direct_registration_read_absent(cluster, "role/llm-ingress-sandbox-reader")
                assert await credential_id() == original_credential_id
                await check_next_turn("after-inference-legacy-settings", "Read the marker with the legacy setting.")
                async with _roll_settings(
                    cluster,
                    "llm-ingress",
                    legacy_settings,
                    "settings.yaml",
                    {},
                    remove={"resolve_workloads_via_policy_service"},
                ):
                    await _assert_direct_registration_read_absent(cluster, "role/llm-ingress-sandbox-reader")
                    assert await credential_id() == original_credential_id
                    await check_next_turn(
                        "after-inference-selector-removal", "Read the marker with selector-free settings."
                    )
                assert await credential_id() == original_credential_id
                await check_next_turn(
                    "after-inference-settings-rollback", "Read the marker after restoring legacy settings."
                )
            assert await credential_id() == original_credential_id
            await check_next_turn(
                "after-inference-selector-free-restore",
                "Read the marker after restoring the original selector-free settings.",
            )
