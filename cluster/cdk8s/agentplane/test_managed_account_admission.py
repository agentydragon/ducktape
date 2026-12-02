"""The Policy Controller writes a ManagedServiceAccount's use only in the shape cdk8s renders for a static
account, acting as the owning account, and never takes over an object that account does not control."""

from __future__ import annotations

import copy
from collections.abc import Callable
from typing import Any, cast

import pytest_bazel
from cdk8s import Chart
from kubernetes_asyncio import client as k8s_client
from more_itertools import one

from agentplane.crd_group import GROUP, VERSION
from agentplane.subjects import ServiceAccountRef
from agentplane.testing.kubernetes_apiserver import (
    KubernetesApiServer,
    dry_run_admitted,
    kubernetes_apiserver,
    wait_until_refused,
)
from cluster.cdk8s.agentplane.kubernetes_account_ref import KubernetesAccountRef
from cluster.cdk8s.agentplane.kubernetes_accounts import KubernetesAccount
from cluster.cdk8s.agentplane.managed_account_admission import add_managed_account_admission

Body = dict[str, Any]

NAMESPACE = "test-policy"
ACCOUNTS_NAMESPACE = "test-policy-accounts"
CONTROLLER = ServiceAccountRef(namespace=NAMESPACE, name="test-policy-controller")
CONTROLLER_USER = f"system:serviceaccount:{CONTROLLER.namespace}:{CONTROLLER.name}"
OTHER_USER = f"system:serviceaccount:{NAMESPACE}:test-other-account"
ACCOUNT = KubernetesAccountRef(namespace=ACCOUNTS_NAMESPACE, name="test-managed-account")
_ACCOUNT_LABEL = "policy.agentplane.allegedly.works/managed-service-account-uid"
_ACCOUNT_ANN = "policy.agentplane.allegedly.works/managed-service-account"
_SOURCE_ANN = "policy.agentplane.allegedly.works/intent-source"
_UID = "3b1c0f1e-7a52-4f0c-9d52-2d7a54f0b2a1"
_PLURAL = "egresscredentials"


def _owned(body: Body, uid: str = _UID) -> Body:
    changed = copy.deepcopy(body)
    changed["metadata"].setdefault("annotations", {}).update({_ACCOUNT_ANN: ACCOUNT.name, _SOURCE_ANN: "postgres"})
    changed["metadata"]["labels"] = {
        "app.kubernetes.io/managed-by": "agentplane-policy-controller",
        "policy.agentplane.allegedly.works/policy-namespace": NAMESPACE,
        _ACCOUNT_LABEL: uid,
    }
    return changed


def _changed(body: Body, edit: Callable[[Body], None]) -> Body:
    changed = copy.deepcopy(body)
    edit(changed)
    return changed


def _renamed(body: Body, name: str) -> Body:
    return _changed(body, lambda b: b["metadata"].update(name=name))


async def _admitted(server: KubernetesApiServer, user: str, body: Body) -> bool:
    async with server.impersonating(user) as impersonating:
        return await dry_run_admitted(
            k8s_client.CustomObjectsApi(impersonating).create_namespaced_custom_object(
                GROUP, VERSION, NAMESPACE, _PLURAL, body, dry_run="All"
            )
        )


async def _replaced(server: KubernetesApiServer, user: str, body: Body) -> bool:
    """Whether `user` may replace the stored object at `body`'s name with `body`."""
    plural = _PLURAL
    current = cast(
        Body,
        await k8s_client.CustomObjectsApi(server.api).get_namespaced_custom_object(
            GROUP, VERSION, NAMESPACE, plural, body["metadata"]["name"]
        ),
    )
    replacement = copy.deepcopy(body)
    replacement["metadata"]["resourceVersion"] = current["metadata"]["resourceVersion"]
    async with server.impersonating(user) as impersonating:
        return await dry_run_admitted(
            k8s_client.CustomObjectsApi(impersonating).replace_namespaced_custom_object(
                GROUP, VERSION, NAMESPACE, plural, body["metadata"]["name"], replacement, dry_run="All"
            )
        )


async def test_controller_writes_only_its_accounts_use(scratch_chart: Chart) -> None:
    # The static account's use is the shape a managed account's must have.
    KubernetesAccount(
        scratch_chart,
        "account",
        account=ACCOUNT,
        policy_namespace=NAMESPACE,
        description="A test account.",
        role_sets=[],
    )
    add_managed_account_admission(
        scratch_chart, namespace=NAMESPACE, controller=CONTROLLER, accounts_namespace=ACCOUNTS_NAMESPACE
    )
    documents = scratch_chart.to_json()
    static_credential = one(d for d in documents if d["kind"] == "EgressCredential")
    credential = _owned(static_credential)

    async with kubernetes_apiserver() as server:
        await server.install_admission_policy(
            one(d for d in documents if d["kind"] == "ValidatingAdmissionPolicy"),
            one(d for d in documents if d["kind"] == "ValidatingAdmissionPolicyBinding"),
            namespaces=[NAMESPACE],
        )
        await wait_until_refused(lambda: _admitted(server, CONTROLLER_USER, static_credential))

        assert await _admitted(server, CONTROLLER_USER, credential)

        refused = {
            "missing UID": _changed(credential, lambda b: b["metadata"]["labels"].pop(_ACCOUNT_LABEL)),
            "an arbitrary UID": _owned(credential, "not-a-uid"),
            "missing intent source": _changed(credential, lambda b: b["metadata"]["annotations"].pop(_SOURCE_ANN)),
            "a credential named for another account": _changed(
                credential, lambda b: b["metadata"]["annotations"].update({_ACCOUNT_ANN: "other"})
            ),
            "a credential at another name": _renamed(credential, "test-other-name"),
            "a credential with a secret source": _changed(
                credential, lambda b: b["spec"].update(source={"secretRef": {"name": "test-secret", "key": "token"}})
            ),
            "a credential acting as another account": _changed(
                credential, lambda b: b["spec"]["source"]["kubernetesServiceAccount"].update(name="test-other-account")
            ),
            "a credential acting in another namespace": _changed(
                credential, lambda b: b["spec"]["source"]["kubernetesServiceAccount"].update(namespace=NAMESPACE)
            ),
        }
        for case, body in refused.items():
            assert not await _admitted(server, CONTROLLER_USER, body), case
            # Schema-valid, and admitted from anyone else: this policy alone refuses it.
            assert await _admitted(server, OTHER_USER, body), case

        # A static account's use at the same name stays the applier's: the controller may not take
        # it over, even into the right shape.
        objects = k8s_client.CustomObjectsApi(server.api)
        await objects.create_namespaced_custom_object(GROUP, VERSION, NAMESPACE, _PLURAL, static_credential)
        assert not await _replaced(server, CONTROLLER_USER, credential)
        async with server.impersonating(CONTROLLER_USER) as impersonating:
            assert not await dry_run_admitted(
                k8s_client.CustomObjectsApi(impersonating).delete_namespaced_custom_object(
                    GROUP, VERSION, NAMESPACE, _PLURAL, static_credential["metadata"]["name"], dry_run="All"
                )
            )

        # Its account's own it may restore, but not hand to the next account of the same name.
        successor = "5d2e7c4a-1b3f-4e6a-8c9d-0f1e2d3c4b5a"
        await objects.delete_namespaced_custom_object(
            GROUP, VERSION, NAMESPACE, _PLURAL, credential["metadata"]["name"]
        )
        await objects.create_namespaced_custom_object(GROUP, VERSION, NAMESPACE, _PLURAL, credential)
        assert await _replaced(server, CONTROLLER_USER, credential)
        async with server.impersonating(CONTROLLER_USER) as impersonating:
            assert await dry_run_admitted(
                k8s_client.CustomObjectsApi(impersonating).delete_namespaced_custom_object(
                    GROUP, VERSION, NAMESPACE, _PLURAL, credential["metadata"]["name"], dry_run="All"
                )
            )
        assert not await _replaced(server, CONTROLLER_USER, _owned(credential, successor))


if __name__ == "__main__":
    pytest_bazel.main()
