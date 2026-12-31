"""App-free Pod Egress scenarios for workload credentials and Kubernetes identity."""

from __future__ import annotations

import contextlib
import json
import secrets

from google.protobuf import json_format
from more_itertools import one

from agentplane.action_service.api import action_service_pb2
from agentplane.controlplane.environments.api import environment_service_pb2
from agentplane.policy.api import policy_service_pb2
from agentplane.proto import identity_pb2
from agentplane.system_tests.deployment import svid_box
from agentplane.system_tests.driver.action_cli import CLI, submission
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.identity import environment_identity
from agentplane.system_tests.driver.policy_objects import PolicyObjects
from agentplane.system_tests.driver.policy_service import actions_policy_client
from agentplane.system_tests.driver.workload_registrations import live_registration
from agentplane.system_tests.scenarios.egress_platform import (
    KUBERNETES_HOST,
    create_kubernetes_probe,
    wait_for_kubernetes_probe,
)
from cluster.cdk8s.agentplane.namespaces import kubernetes_accounts_namespace

# The runner container calls the Action Service as the Environment; the box alone mounts its SVID.
_SANDBOX_GROUP = "sandbox"
_BOX_CONTAINER = "sandbox"
_RUNNER_CONTAINER = "environment-runtime"
_BOX_SVID_DIR = "/run/agentplane/workload-svid"


async def a_command_box_presents_its_own_svid(
    cluster: Cluster, view: environment_service_pb2.EnvironmentDescriptor, policy_objects: PolicyObjects
) -> None:
    """A box the sandbox Actions create for an Environment presents its own WorkloadCredential's SVID,
    subject the caller: rules, Kubernetes substitution and refusals as the caller, no credential in
    the workload container, and nothing once its record is revoked."""
    async with create_kubernetes_probe(cluster, view) as (configmap, namespace, expected, account, policy_set):
        caller = (await environment_identity(cluster, view)).name
        service_profile = "fixture-service"
        set_name, binding_name = await policy_objects.bind(
            view,
            "box",
            [
                {"exactActions": {}, "actions": {_SANDBOX_GROUP: {"names": ["create"]}}},
                {
                    "exactActions": {},
                    "actions": {"egress_rules": {"names": ["GetRules"]}},
                    "executionProfileId": service_profile,
                },
            ],
        )

        async def read_action_policy() -> action_service_pb2.CallerActionPolicy:
            printed = await cluster.exec(
                view.kubernetes_diagnostics.pod.name,
                CLI,
                "--json",
                "rpc",
                "actions",
                "GetActionPolicy",
                "{}",
                container=_RUNNER_CONTAINER,
            )
            policy = action_service_pb2.GetActionPolicyResponse()
            json_format.Parse(one(line for line in printed.splitlines() if line.startswith("{")), policy)
            return policy.action_policy

        await policy_objects.wait_for_effective_policy(
            read_action_policy, identity_name=caller, binding_sets={binding_name: {set_name}}
        )
        printed = await cluster.exec(
            view.kubernetes_diagnostics.pod.name,
            CLI,
            "--json",
            *submission(
                "egress_rules", "GetRules", {}, profile=service_profile, title="Read the service's own rules", wait=True
            ),
            container=_RUNNER_CONTAINER,
        )
        receipt = json_format.Parse(printed, action_service_pb2.ActionRequest())
        assert receipt.state == action_service_pb2.ACTION_STATE_SUCCEEDED, printed
        assert json_format.MessageToDict(receipt.execution.result) == {}, printed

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
                    profile=None,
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
            assert record.subject_identity_name == caller
            assert record.pod_name == pod

            await wait_for_kubernetes_probe(
                in_box, configmap=configmap, namespace=namespace, value=expected, credential=policy_set
            )
            rules = json.loads(await in_box(CLI, "egress", "rules", "--json"))
            assert rules["identity"] == {"name": caller, "uid": record.subject_identity_uid}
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
    assert record.credential_id, record
    pod_uid = json.loads(await cluster.kubectl("get", "pod", pod, "-o", "json"))["metadata"]["uid"]
    async with actions_policy_client(cluster) as actions:
        await actions.revoke_action_box_registration(
            policy_service_pb2.WorkloadRegistrationOwner(
                namespace=cluster.namespace,
                name=pod,
                subject=identity_pb2.Identity(name=record.subject_identity_name, uid=record.subject_identity_uid),
            ),
            record_uid=record.uid,
            pod_uid=pod_uid,
            credential_id=record.credential_id,
        )
