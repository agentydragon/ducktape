"""Retained cert-manager/trust-manager installation and admission readiness."""

import subprocess
from collections.abc import Callable
from time import monotonic
from typing import Any

import yaml
from tenacity import Retrying, retry_if_exception, stop_after_delay, wait_fixed

from agentplane.system_tests.driver.tracing import tracer
from agentplane.system_tests.k3s.release_manifests import release_manifest

Kubectl = Callable[..., str]
NAMESPACE = "cert-manager"
READY_SECONDS = 180


def releases() -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    return release_manifest("CERT_MANAGER_INSTALL_RLOCATION"), release_manifest("TRUST_MANAGER_INSTALL_RLOCATION")


def _admit(kubectl: Kubectl, *command: str, manifest: str, probe: bool) -> None:
    # A real apply can race a webhook restart after the initial dry-run.
    # Only replay Bundle applies refused before admission by the missing endpoint.
    def retryable(error: BaseException) -> bool:
        return isinstance(error, RuntimeError) and (
            probe or ("no endpoints available" in str(error) and "trust-manager" in str(error))
        )

    try:
        for attempt in Retrying(
            stop=stop_after_delay(READY_SECONDS), wait=wait_fixed(1), retry=retry_if_exception(retryable), reraise=True
        ):
            with attempt:
                kubectl(*command, "-f", "-", input_text=manifest, timeout=20)
    except (RuntimeError, subprocess.TimeoutExpired) as error:
        try:
            error.add_note(
                kubectl("get", "deployments,pods,endpointslices", "-n", NAMESPACE, "-o", "wide", check=False, timeout=5)
            )
        except Exception as diagnostic:
            error.add_note(f"PKI diagnostics failed: {diagnostic}")
        raise


def _wait_for_api(kubectl: Kubectl, resource: dict[str, Any]) -> None:
    # Available Pods precede CA injection into webhook configurations. Exercise admission itself.
    _admit(kubectl, "create", "--dry-run=server", manifest=yaml.safe_dump(resource), probe=True)


def apply_bundles(kubectl: Kubectl, bundles: list[dict[str, Any]]) -> None:
    if bundles:
        _admit(kubectl, "apply", manifest=yaml.safe_dump_all(bundles), probe=False)


def _admission_probes() -> tuple[dict[str, Any], dict[str, Any]]:
    return (
        {
            "apiVersion": "cert-manager.io/v1",
            "kind": "ClusterIssuer",
            "metadata": {"name": "test-cert-manager-admission"},
            "spec": {"selfSigned": {}},
        },
        {
            "apiVersion": "trust.cert-manager.io/v1alpha1",
            "kind": "Bundle",
            "metadata": {"name": "test-trust-manager-admission"},
            "spec": {
                "sources": [{"secret": {"name": "test-runner-root", "key": "ca.crt"}}],
                "target": {"configMap": {"key": "ca-certificates.crt"}},
            },
        },
    )


def _install(kubectl: Kubectl, objects: list[dict[str, Any]], probe: dict[str, Any]) -> None:
    kubectl("apply", "--server-side", "-f", "-", input_text=yaml.safe_dump_all(objects))
    crds = [f"crd/{doc['metadata']['name']}" for doc in objects if doc["kind"] == "CustomResourceDefinition"]
    # kubectl's condition waiter errors while a new CRD's conditions are still null.
    deadline = monotonic() + READY_SECONDS
    for attempt in Retrying(
        stop=stop_after_delay(READY_SECONDS),
        wait=wait_fixed(1),
        retry=retry_if_exception(
            lambda error: isinstance(error, RuntimeError) and ".status.conditions accessor error: <nil>" in str(error)
        ),
        reraise=True,
    ):
        with attempt:
            kubectl(
                "wait", "--for=condition=Established", *crds,
                f"--timeout={max(0, deadline - monotonic()):.3f}s",
            )  # fmt: skip
    for doc in objects:
        if doc["kind"] == "Deployment":
            kubectl(
                "-n", NAMESPACE, "rollout", "status", f"deployment/{doc['metadata']['name']}",
                f"--timeout={READY_SECONDS}s",
            )  # fmt: skip
    _wait_for_api(kubectl, probe)


@tracer.start_as_current_span("system_test.pki.controllers")
def install(kubectl: Kubectl, cert_manager: list[dict[str, Any]], trust_manager: list[dict[str, Any]]) -> None:
    cert_manager_probe, trust_manager_probe = _admission_probes()
    _install(kubectl, cert_manager, cert_manager_probe)
    _install(kubectl, trust_manager, trust_manager_probe)


def prepare(
    kubectl: Kubectl, cert_manager: list[dict[str, Any]], trust_manager: list[dict[str, Any]], *, warm: bool
) -> None:
    if not warm:
        install(kubectl, cert_manager, trust_manager)
    else:
        for doc in cert_manager + trust_manager:
            if doc["kind"] == "Deployment":
                kubectl(
                    "-n", NAMESPACE, "rollout", "status", f"deployment/{doc['metadata']['name']}",
                    f"--timeout={READY_SECONDS}s",
                )  # fmt: skip
        for probe in _admission_probes():
            _wait_for_api(kubectl, probe)
