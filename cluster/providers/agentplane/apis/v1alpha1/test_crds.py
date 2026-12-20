"""Exercise the generated managed resource CRDs against Kubernetes admission."""

from typing import Any

import pytest
import pytest_bazel
import yaml
from kubernetes_asyncio import client as k8s
from kubernetes_asyncio.client.exceptions import ApiException
from python.runfiles import Runfiles

from agentplane.testing.kubernetes_apiserver import kubernetes_apiserver

GROUP = "agentplane.m.allegedly.works"


def _resource(
    kind: str, name: str, spec: dict[str, Any], reference_policies: dict[str, Any] | None = None
) -> dict[str, Any]:
    resource: dict[str, Any] = {
        "apiVersion": f"{GROUP}/v1alpha1",
        "kind": kind,
        "metadata": {"name": name},
        "spec": {"forProvider": spec},
    }
    if reference_policies is not None:
        resource["spec"]["referencePolicies"] = reference_policies
    return resource


async def test_generated_crds_validate_the_agentplane_specs() -> None:
    directory = Runfiles.CreateOrRaise().root() / "ducktape/cluster/providers/agentplane/apis/v1alpha1/crds"
    crd_paths = sorted(directory.glob("*.yaml"))
    assert crd_paths

    async with kubernetes_apiserver() as server:
        await server.install_crds(*(yaml.safe_load(path.read_text()) for path in crd_paths))
        await k8s.CoreV1Api(server.api).create_namespace(k8s.V1Namespace(metadata=k8s.V1ObjectMeta(name="test")))
        api = k8s.CustomObjectsApi(server.api)

        action_rule = {
            "type": "action_auto_approve",
            "policy": {
                "type": "argument_schema",
                "actions": {"testGroup": ["testAction"]},
                "schema": {"properties": {"testArgument": {"type": "string"}}, "required": ["testArgument"]},
            },
        }
        pod_template = {"spec": {"containers": [{"name": "test-runtime", "image": "test-image:1"}]}}
        state_volume = {"name": "test-state", "claim": {}, "layout": {"type": "DirectoryTree"}}
        for kind, plural, valid, invalid in (
            (
                "KubernetesRoleSet",
                "kubernetesrolesets",
                {"rules": [{"type": "cluster_role_binding", "clusterRole": "read"}]},
                {"rules": [{"type": "role_binding", "clusterRole": "read"}]},
            ),
            (
                "ServiceAccountGrant",
                "serviceaccountgrants",
                {"roleSets": ["read"], "serviceAccount": {"namespace": "test", "name": "reader"}},
                {"roleSets": [], "serviceAccount": {"namespace": "test", "name": "reader"}},
            ),
            ("Identity", "identities", {"description": "A test agent"}, {"description": ""}),
            (
                "StandingWorkloadRegistration",
                "standingworkloadregistrations",
                {"identityName": "test-agent", "identityUid": "identity-uid"},
                {"identityName": ""},
            ),
            ("PolicySet", "policysets", {"rules": [action_rule]}, {"rules": [{"type": "egress"}]}),
            (
                "EnvironmentTemplate",
                "environmenttemplates",
                {"pod": pod_template, "stateVolume": state_volume},
                {"pod": pod_template, "vm": {}, "stateVolume": state_volume},
            ),
        ):
            admitted = await api.create_namespaced_custom_object(
                GROUP, "v1alpha1", "test", plural, _resource(kind, "valid", valid)
            )
            assert admitted["spec"]["forProvider"] == valid
            with pytest.raises(ApiException) as rejected:
                await api.create_namespaced_custom_object(
                    GROUP, "v1alpha1", "test", plural, _resource(kind, "invalid", invalid)
                )
            assert rejected.value.status == 422

        await _check_egress_credentials(api)
        await _check_policy_set_rules(api)
        await _check_policy_bindings(api)
        await _check_reference_policies(api)
        await _check_standing_workload_reference_policies(api)


async def _check_egress_credentials(api: k8s.CustomObjectsApi) -> None:
    async def check_spec(name: str, spec: dict[str, Any], valid: bool) -> None:
        async def submit() -> Any:
            return await api.create_namespaced_custom_object(
                GROUP, "v1alpha1", "test", "egresscredentials", _resource("EgressCredential", name, spec)
            )

        if valid:
            assert (await submit())["spec"]["forProvider"] == spec
        else:
            with pytest.raises(ApiException) as rejected:
                await submit()
            assert rejected.value.status == 422

    async def create(name: str, source: dict[str, Any], targets: list[dict[str, str]], valid: bool) -> None:
        await check_spec(name, {"description": "API token", "source": source, "targets": targets}, valid)

    source_cases: list[tuple[dict[str, Any], bool]] = [
        ({"secretRef": {"name": "api-token", "key": "token"}}, True),
        ({"kubernetesServiceAccount": {"namespace": "accounts", "name": "diagnostics"}}, True),
        ({}, False),
        ({"authenticatedWorkloadToken": {}}, False),
        ({"projectedWorkloadToken": {"audience": "kubernetes"}}, False),
        (
            {
                "secretRef": {"name": "api-token", "key": "token"},
                "kubernetesServiceAccount": {"namespace": "accounts", "name": "diagnostics"},
            },
            False,
        ),
    ]
    target_cases = [
        ({"method": "wholeValue", "header": "Authorization"}, True),
        ({"method": "schemeToken", "header": "Authorization", "scheme": "Bearer"}, True),
        ({"method": "basicUsername", "header": "Authorization"}, True),
        ({"method": "basicPassword", "header": "Authorization"}, True),
        ({"method": "basicWhole", "header": "Authorization"}, True),
        ({"method": "jsonField", "field": "password"}, True),
        ({"method": "jsonField", "field": "f" * 256}, True),
        ({"method": "jsonField"}, False),
        ({"method": "jsonField", "field": "password", "header": "Authorization"}, False),
        ({"method": "jsonField", "field": "password", "scheme": "Bearer"}, False),
        ({"method": "jsonField", "field": ""}, False),
        ({"method": "jsonField", "field": "f" * 257}, False),
        ({"method": "wholeValue", "header": "Authorization", "scheme": "Bearer"}, False),
        ({"method": "wholeValue", "field": "password"}, False),
        ({"method": "schemeToken", "header": "Authorization"}, False),
        ({"method": "unknownMethod", "header": "Authorization"}, False),
    ]
    secret = {"secretRef": {"name": "api-token", "key": "token"}}
    for index, (source, valid) in enumerate(source_cases):
        await create(
            f"source-{index}", source, [{"method": "schemeToken", "header": "Authorization", "scheme": "Bearer"}], valid
        )
    for index, (target, valid) in enumerate(target_cases):
        await create(f"target-{index}", secret, [target], valid)

    # The account source substitutes the proxy's own bearer, so it admits that one target only.
    account = {"namespace": "accounts", "name": "shared-diagnostics"}
    bearer = {"method": "schemeToken", "header": "Authorization", "scheme": "Bearer"}
    account_cases: list[tuple[dict[str, Any], list[dict[str, str]], bool]] = [
        ({"kubernetesServiceAccount": account}, [bearer], True),
        (
            {"kubernetesServiceAccount": account},
            [{"method": "schemeToken", "header": "authorization", "scheme": "bearer"}],
            True,
        ),
        ({"kubernetesServiceAccount": account}, [{"method": "wholeValue", "header": "Authorization"}], False),
        ({"kubernetesServiceAccount": account}, [{"method": "jsonField", "field": "token"}], False),
        (
            {"kubernetesServiceAccount": account},
            [{"method": "schemeToken", "header": "X-Token", "scheme": "Bearer"}],
            False,
        ),
        ({"kubernetesServiceAccount": account}, [bearer, bearer], False),
        ({"kubernetesServiceAccount": {**account, "namespace": "Accounts"}}, [bearer], False),
        ({"kubernetesServiceAccount": {**account, "name": "a:b"}}, [bearer], False),
        ({"kubernetesServiceAccount": {"namespace": "accounts"}}, [bearer], False),
        ({"kubernetesServiceAccount": account, **secret}, [bearer], False),
    ]
    for index, (source, targets, valid) in enumerate(account_cases):
        await create(f"account-{index}", source, targets, valid)

    # A credential needs a non-empty description, a source and at least one target.
    complete: dict[str, Any] = {"description": "API token", "source": secret, "targets": [bearer]}
    spec_cases: list[tuple[dict[str, Any], bool]] = [
        (complete, True),
        ({**complete, "description": ""}, False),
        ({**complete, "targets": []}, False),
        *(({key: value for key, value in complete.items() if key != omitted}, False) for omitted in complete),
    ]
    for index, (spec, valid) in enumerate(spec_cases):
        await check_spec(f"spec-{index}", spec, valid)


async def _check_policy_set_rules(api: k8s.CustomObjectsApi) -> None:
    async def create(name: str, rule: dict[str, Any]) -> Any:
        return await api.create_namespaced_custom_object(
            GROUP, "v1alpha1", "test", "policysets", _resource("PolicySet", name, {"rules": [rule]})
        )

    def action(kind: str, **fields: Any) -> dict[str, Any]:
        return {"type": "action_auto_approve", "policy": {"type": kind, "actions": {"g": ["a"]}, **fields}}

    def inbox(targets: dict[str, Any], **fields: Any) -> dict[str, Any]:
        return {"type": "session_inbox_access", "operations": ["send_message"], "targets": targets, **fields}

    def environment(environments: list[dict[str, Any]], **fields: Any) -> dict[str, Any]:
        return {"type": "environment", "operations": ["resume"], "environments": environments, **fields}

    pinned = {"name": "dev-1", "uid": "3b1c0f1e-7a52-4f0c-9d52-2d7a54f0b2a1"}

    rules: tuple[dict[str, Any], ...] = (
        {"type": "kubernetes_role_binding", "role": {"kind": "Role", "name": "reader"}, "namespaces": ["team-a"]},
        {"type": "kubernetes_cluster_role_binding", "clusterRole": "reader"},
        {"type": "egress", "hosts": ["api.example.com"], "credentialRef": {"name": "token"}, "clusterInternal": False},
        action("exact_actions"),
        action("exact_actions", executionProfileId=None),
        action("exact_actions", executionProfileId="calling-identity"),
        action("argument_schema", schema={"type": "object", "x-extension": {"keep": True}}),
        action("argument_schema", schema={}),
        action("github_repository", owner="owner", repository="repo"),
        action("github_public_repository"),
        action("home_assistant_entity_control", entities={"light.office": ["turn_on"]}),
        inbox({"sandboxes": [pinned]}),
        inbox({"allSandboxes": True}),
        inbox({"inboxTags": ["test-group"], "sandboxes": [pinned]}),
        environment(
            [
                {
                    "sandbox": {"name": "worker", "uid": "3b1c0f1e-7a52-4f0c-9d52-2d7a54f0b2a1"},
                    "boundIdentity": {"name": "worker"},
                }
            ]
        ),
        environment([{"boundIdentity": {"name": "worker"}}]),
        environment([{"boundIdentity": pinned}]),
        environment([{"boundIdentity": {"self": True}}]),
        environment([{"boundIdentity": {"self": True}}], operations=["bind_session"]),
        environment([{"sandbox": pinned}], operations=["read"]),
        environment(
            [{"sandbox": pinned, "boundIdentity": {"name": "worker"}}], operations=["read", "resume", "bind_session"]
        ),
        environment([{"sandbox": pinned}, {"boundIdentity": {"self": True}}]),
    )
    for index, rule in enumerate(rules):
        created = await create(f"policy-{index}", rule)
        policy = rule.get("policy", {})
        for field in ("schema", "executionProfileId"):
            if field in policy:
                assert created["spec"]["forProvider"]["rules"][0]["policy"][field] == policy[field]

    invalid_rules = (
        {"type": "action_auto_approve"},
        {"type": "kubernetes_role_binding", "role": {"kind": "Role", "name": "reader"}},
        {
            "type": "kubernetes_role_binding",
            "role": {"kind": "Role", "name": "reader"},
            "namespaces": ["team-a"],
            "clusterInternal": False,
        },
        {"type": "kubernetes_cluster_role_binding", "clusterRole": "reader", "namespaces": ["team-a"]},
        {"type": "egress", "hosts": ["*example.com"]},
        {"type": "egress", "hosts": ["*"], "credentialRef": {"name": "token"}},
        {"type": "egress", "hosts": ["*"], "clusterInternal": True},
        action("exact_actions", schema={}),
        action("exact_actions", executionProfileId=""),
        action("exact_actions", executionProfileId="*"),
        action("argument_schema"),
        action("github_repository", owner="owner"),
        action("home_assistant_entity_control"),
        inbox({}),
        inbox({"allSandboxes": False}),
        inbox({"inboxTags": []}),
        inbox({"inboxTags": [""]}),
        inbox({"sandboxes": [{"name": "coordinator"}]}),
        environment([{"sandbox": {"name": "worker"}}]),
        inbox({"sandboxes": [{"name": "dev-1", "uid": "dev-1"}]}),
        inbox({"allSandboxes": True}, hosts=["api.example.com"]),
        {"type": "session_inbox_access", "operations": ["read_transcript"], "targets": {"allSandboxes": True}},
        {"type": "session_inbox_access", "targets": {"allSandboxes": True}},
        {"type": "egress", "hosts": ["api.example.com"], "operations": ["send_message"]},
        {**action("exact_actions"), "targets": {"allSandboxes": True}},
        {"type": "environment", "operations": ["resume"]},
        {"type": "environment", "environments": [{"sandbox": {"name": "worker"}}]},
        environment([{"sandbox": {"name": "worker"}}], operations=["send_message"]),
        environment([{"sandbox": {"name": "worker"}}], operations=["bind_session"]),
        environment([{"sandbox": {"name": "worker"}}], operations=["resume", "bind_session"]),
        environment([{"boundIdentity": {"self": True}}], operations=["delete"]),
        environment([{}]),
        environment([{"sandbox": {}}]),
        environment([{"boundIdentity": {}}]),
        environment([{"boundIdentity": {"self": True, "uid": pinned["uid"]}}]),
        environment([{"boundIdentity": {"name": "worker", "self": True}}]),
        environment([{"sandbox": {"name": "worker"}}], targets={"allSandboxes": True}),
    )
    for rule in invalid_rules:
        with pytest.raises(ApiException) as rejected:
            await create("invalid-rule", rule)
        assert rejected.value.status == 422, rejected.value.body

    credential_ref = {
        "type": "egress",
        "hosts": ["api.example.com"],
        "credentialRef": {"name": "token", "uid": "3b1c0f1e-7a52-4f0c-9d52-2d7a54f0b2a1"},
    }
    resource = _resource(
        "PolicySet",
        "resolved-credential",
        {"rules": [credential_ref]},
        {"credentials": {"token": {"resolve": "Always"}}},
    )
    created = await api.create_namespaced_custom_object(GROUP, "v1alpha1", "test", "policysets", resource)
    assert created["spec"]["forProvider"]["rules"][0]["credentialRef"] == credential_ref["credentialRef"]
    assert created["spec"]["referencePolicies"] == {"credentials": {"token": {"resolve": "Always"}}}


async def _check_policy_bindings(api: k8s.CustomObjectsApi) -> None:

    async def create(name: str, spec: dict[str, Any]) -> Any:
        return await api.create_namespaced_custom_object(
            GROUP, "v1alpha1", "test", "policybindings", _resource("PolicyBinding", name, spec)
        )

    async def rejects_create(spec: dict[str, Any]) -> None:
        with pytest.raises(ApiException) as rejected:
            await create("invalid-binding", spec)
        assert rejected.value.status == 422, rejected.value.body

    service_account: dict[str, Any] = {"namespace": "test", "name": "test-workload"}
    identity: dict[str, Any] = {"identity": {"name": "test-agent"}}
    for name, subject in (("test-service-account", service_account), ("test-identity", identity)):
        created = await create(name, {"subject": subject, "policySets": ["basic"]})
        assert created["spec"]["forProvider"]["subject"] == subject

    pin = {"uid": "11111111-1111-4111-8111-111111111111"}
    direct = {"subject": {"identity": pin}, "policySetRefs": [pin]}
    created = await create("direct-pins", direct)
    assert created["spec"]["forProvider"] == direct
    await rejects_create({"subject": identity, "policySetRefs": []})

    for subject in (
        {**service_account, **identity},
        {"namespace": "test", **identity},
        {},
        {"namespace": "test"},
        {"name": "test-workload"},
        {**service_account, "name": ""},
        {**service_account, "namespace": ""},
        {"identity": {"name": ""}},
    ):
        await rejects_create({"subject": subject, "policySets": ["basic"]})

    for spec in ({"policySets": ["basic"]}, {"subject": service_account}):
        await rejects_create(spec)
    for policy_sets in ([], [""]):
        await rejects_create({"subject": service_account, "policySets": policy_sets})


async def _check_reference_policies(api: k8s.CustomObjectsApi) -> None:
    service_account_grant = _resource(
        "ServiceAccountGrant",
        "role-set-resolution",
        {"roleSets": ["read"], "serviceAccount": {"namespace": "test", "name": "reader"}},
        {"roleSets": {"read": {"resolve": "Always"}}},
    )
    created = await api.create_namespaced_custom_object(
        GROUP, "v1alpha1", "test", "serviceaccountgrants", service_account_grant
    )
    assert created["spec"]["referencePolicies"] == {"roleSets": {"read": {"resolve": "Always"}}}

    binding = _resource(
        "PolicyBinding",
        "identity-resolution",
        {"subject": {"identity": {"name": "test-agent"}}, "policySets": ["basic"]},
        {"identity": {"resolve": "IfNotPresent"}, "policySets": {"basic": {"resolve": "Always"}}},
    )
    created = await api.create_namespaced_custom_object(GROUP, "v1alpha1", "test", "policybindings", binding)
    assert created["spec"]["referencePolicies"] == binding["spec"]["referencePolicies"]

    invalid = _resource(
        "PolicyBinding",
        "invalid-reference-policy",
        {"subject": {"identity": {"name": "test-agent"}}, "policySets": ["basic"]},
        {"policySets": {"basic": {"resolve": "Sometimes"}}},
    )
    with pytest.raises(ApiException) as rejected:
        await api.create_namespaced_custom_object(GROUP, "v1alpha1", "test", "policybindings", invalid)
    assert rejected.value.status == 422, rejected.value.body


async def _check_standing_workload_reference_policies(api: k8s.CustomObjectsApi) -> None:
    declaration = _resource(
        "StandingWorkloadRegistration",
        "identity-resolution",
        {"identityName": "test-agent"},
        {"identity": {"resolve": "Always"}},
    )
    created = await api.create_namespaced_custom_object(
        GROUP, "v1alpha1", "test", "standingworkloadregistrations", declaration
    )
    assert created["spec"]["referencePolicies"] == declaration["spec"]["referencePolicies"]

    invalid = _resource(
        "StandingWorkloadRegistration",
        "invalid-identity-resolution",
        {"identityName": "test-agent"},
        {"identity": {"resolve": "Sometimes"}},
    )
    with pytest.raises(ApiException) as rejected:
        await api.create_namespaced_custom_object(GROUP, "v1alpha1", "test", "standingworkloadregistrations", invalid)
    assert rejected.value.status == 422, rejected.value.body


if __name__ == "__main__":
    pytest_bazel.main()
