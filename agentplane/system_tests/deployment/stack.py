"""A bare-k3s Agentplane stack on one RBE action, for tests to drive.

Starts k3s with kube-proxy and no Cilium, loads the Bazel-built service images, applies the composed
manifest and yields the app's address and the test operator's ID token once every Deployment is Available.
It fails at the first Deployment that does not, with the Pod states and logs of whatever did not start.

The test process reaches the app by its in-cluster Service name, which it resolves through `/etc/hosts`:
OIDC redirects name it.
"""

import asyncio
import contextlib
import contextvars
import json
import logging
import os
import shutil
import subprocess
import tempfile
import time
from collections.abc import Callable, Iterator
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass
from datetime import timedelta
from pathlib import Path
from typing import Any

import yaml

from agentplane.system_tests.deployment import certificates, process_traces, rendered_fixture
from agentplane.system_tests.deployment.operator_tokens import OperatorTokens
from agentplane.system_tests.deployment.virtualization import (
    GuestLifecycle,
    RetainedInfrastructure,
    RuntimeFactory,
    WorkspaceStorage,
)
from agentplane.system_tests.driver.cluster import Cluster
from agentplane.system_tests.driver.environment_records import records_command
from agentplane.system_tests.driver.fixture_database import POSTGRES, POSTGRES_NAME
from agentplane.system_tests.driver.native_platform import template_writer_client
from agentplane.system_tests.driver.policy_service import policy_manager_client
from agentplane.system_tests.driver.tracing import tracer
from agentplane.system_tests.k3s import baseline, pki_infrastructure
from agentplane.system_tests.k3s.baseline import K3s, run
from agentplane.system_tests.k3s.namespaces import CREDENTIALS_NAMESPACE
from agentplane.system_tests.vm import guest_root
from cluster.cdk8s.agentplane.namespaces import kubernetes_accounts_namespace
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

logger = logging.getLogger(__name__)

DEPLOY_TIMEOUT_SECONDS = 480
# Native pprof handlers finalize only after their requested duration. This cap exceeds the longest
# measured cold import envelope (325s); metadata records post-phase capture and any teardown wait.
CONTAINERD_IMAGE_IMPORT_PROFILE_SECONDS = 420
CONTAINERD_CPU_PROFILE_MAX_BYTES = 16 * 2**20
CONTAINERD_RUNTIME_TRACE_MAX_BYTES = 128 * 2**20
IMAGE_IMPORT_PROFILES_ENV = "AGENTPLANE_PROFILE_IMAGE_IMPORTS"
# Marks the `/etc/hosts` lines a stack wrote, which the next stack on a recycled runner replaces.
HOSTS_MARKER = "# k3s-env"
# Outlasts the longest suite, whose `enormous` size allows 3600 s.
OPERATOR_TOKEN_LIFETIME = timedelta(hours=1)


def _image_import_profiles_enabled() -> bool:
    value = os.environ.get(IMAGE_IMPORT_PROFILES_ENV, "0")
    if value not in {"0", "1"}:
        raise ValueError(f"{IMAGE_IMPORT_PROFILES_ENV} must be exactly '0' or '1', got {value!r}")
    return value == "1"


def _start_containerd_import_profiles(
    k3s: K3s, cleanup: contextlib.ExitStack, *, enabled: bool, cold_baseline: bool
) -> list[baseline.ContainerdProfileCapture]:
    if not enabled:
        return []

    outputs = undeclared_outputs_dir()
    durations = (
        {"profile": CONTAINERD_IMAGE_IMPORT_PROFILE_SECONDS, "trace": CONTAINERD_IMAGE_IMPORT_PROFILE_SECONDS}
        if cold_baseline
        else {"profile": 15, "trace": 5}
    )
    limits = {"profile": CONTAINERD_CPU_PROFILE_MAX_BYTES, "trace": CONTAINERD_RUNTIME_TRACE_MAX_BYTES}
    return [
        cleanup.enter_context(
            k3s.profile_containerd(
                kind,
                seconds,
                outputs / ("containerd-import.cpu.pprof" if kind == "profile" else "containerd-import.runtime.trace"),
                max_output_bytes=limits[kind],
                phase_span_name="system_test.stack.setup" if cold_baseline else None,
            )
        )
        for kind, seconds in durations.items()
    ]


@tracer.start_as_current_span("system_test.pki.fixture_ca")
def _openssl_ca(work: Path) -> tuple[str, str]:
    key, cert = work / "ca.key", work / "ca.crt"
    run("openssl", "ecparam", "-name", "prime256v1", "-genkey", "-noout", "-out", str(key))
    run(
        "openssl",
        "req",
        "-x509",
        "-new",
        "-key",
        str(key),
        "-days",
        "3",
        "-subj",
        "/CN=agentplane-egress-root-ca",
        "-addext",
        "basicConstraints=critical,CA:TRUE",
        "-out",
        str(cert),
    )
    return cert.read_text(), key.read_text()


@dataclass(frozen=True)
class StackInputs:
    fixture: rendered_fixture.RenderedFixture
    binary: Path
    image_layouts: dict[str, Path]
    pki_image_layouts: dict[str, Path]
    vm_image_layouts: dict[str, Path]
    guest_image_layouts: dict[str, Path]


@dataclass(frozen=True)
class Stack:
    k3s: K3s
    cluster: Cluster
    base_url: str | None
    # The test operator's ID token, which the app accepts as a bearer.
    token: str | None


@tracer.start_as_current_span("system_test.network.resolve")
def _resolve_on_node(k3s: K3s, fixture: rendered_fixture.RenderedFixture) -> None:
    """Resolve the Services a browser reaches by name for this process, as the cluster DNS does for Pods,
    replacing what the last stack on a recycled runner wrote."""
    hosts = Path("/etc/hosts")
    kept = [line for line in hosts.read_text().splitlines() if not line.endswith(HOSTS_MARKER)]
    for service in fixture.browser_services:
        address = k3s.kubectl(
            "get", "service", "-n", fixture.namespace, service.name, "-o", "jsonpath={.spec.clusterIP}"
        )
        kept.append(f"{address} {service.host} {service.fqdn} {HOSTS_MARKER}")
    # Rewritten in place: the file may be a mount.
    hosts.write_text("\n".join(kept) + "\n")


def _container_images(spec: dict[str, Any]) -> set[str]:
    return {container["image"] for container in spec.get("initContainers", []) + spec["containers"]}


def _pod_images(spec: dict[str, Any]) -> set[str]:
    # The runner disk is mounted as an image volume, independently of the container image.
    return _container_images(spec) | {
        volume["image"]["reference"] for volume in spec.get("volumes", []) if "image" in volume
    }


def _deployment_images(objects: list[dict[str, Any]]) -> set[str]:
    return {
        image
        for doc in objects
        if doc["kind"] == "Deployment"
        for image in _pod_images(doc["spec"]["template"]["spec"])
    }


def _pod_bootstrap(objects: list[dict[str, Any]], namespace: str) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Split off the database and its prerequisites. Unknown workloads wait for all service images."""
    early, later = [], []
    for doc in objects:
        database = (
            doc["kind"] == "Deployment"
            and doc["metadata"].get("namespace") == namespace
            and doc["metadata"]["name"] == POSTGRES_NAME
        )
        if database or doc["kind"] in {
            "ConfigMap",
            "Secret",
            "Service",
            "ServiceAccount",
            "Certificate",
            "Issuer",
            "ClusterIssuer",
        }:
            early.append(doc)
        else:
            later.append(doc)
    return early, later


def _runtime_images(objects: list[dict[str, Any]]) -> set[str]:
    workload_kinds = {"Deployment", "DaemonSet", "StatefulSet", "ReplicaSet", "Job"}
    return {
        container["image"]
        for doc in objects
        if doc["kind"] in workload_kinds
        for container in (
            doc["spec"]["template"]["spec"].get("initContainers", [])
            + doc["spec"]["template"]["spec"].get("containers", [])
        )
    }


def _pod_template_images(objects: list[dict[str, Any]]) -> set[str]:
    return {image for doc in objects if doc["kind"] == "PodTemplate" for image in _pod_images(doc["template"]["spec"])}


def _firecracker_container_images(objects: list[dict[str, Any]]) -> set[str]:
    configs = [
        config
        for doc in objects
        if doc["kind"] == "EnvironmentTemplate"
        if (config := doc["spec"]["forProvider"].get("firecracker")) is not None
    ]
    disks = {config[field] for config in configs for field in ("bootImage", "runnerImage")}
    return {image for config in configs for image in _container_images(config["pod"]["spec"])} - disks


async def _seed_policies(cluster: Cluster, objects: list[dict[str, Any]]) -> None:
    async with policy_manager_client(cluster) as client:
        for obj in objects:
            if obj["kind"] == "EgressCredential":
                await client.create_egress_credential(obj["metadata"]["name"], obj["spec"]["forProvider"])
            elif obj["kind"] == "PolicySet":
                await client.create_policy_set(obj["metadata"]["name"], obj["spec"]["forProvider"])
        for obj in objects:
            if obj["kind"] == "PolicyBinding":
                await client.create_policy_binding(obj["metadata"]["name"], obj["spec"]["forProvider"])


async def _seed_templates(cluster: Cluster, objects: list[dict[str, Any]]) -> None:
    """Write each rendered template where Environments reads it, as staging's Crossplane provider does."""
    async with template_writer_client(cluster) as environment:
        for obj in objects:
            await environment.create_template(obj["metadata"]["name"], obj["spec"]["forProvider"])


def _ready_fixture_postgres_pod(
    pods: list[dict[str, Any]], replica_sets: list[dict[str, Any]], deployment_uid: str
) -> dict[str, Any]:
    replica_set_uids = {
        replica_set["metadata"]["uid"]
        for replica_set in replica_sets
        if any(
            owner.get("controller") is True and owner.get("kind") == "Deployment" and owner.get("uid") == deployment_uid
            for owner in replica_set["metadata"].get("ownerReferences", [])
        )
    }
    ready_pods = [
        pod
        for pod in pods
        if pod["status"].get("phase") == "Running"
        and not pod["metadata"].get("deletionTimestamp")
        and any(
            condition.get("type") == "Ready" and condition.get("status") == "True"
            for condition in pod["status"].get("conditions", [])
        )
        and any(
            owner.get("controller") is True
            and owner.get("kind") == "ReplicaSet"
            and owner.get("uid") in replica_set_uids
            for owner in pod["metadata"].get("ownerReferences", [])
        )
    ]
    if len(ready_pods) != 1:
        raise RuntimeError(
            f"expected one Ready, non-terminating fixture PostgreSQL Pod owned by {POSTGRES}, found {len(ready_pods)}"
        )
    return ready_pods[0]


def _baseline_evidence(
    k3s: K3s,
    fixture: rendered_fixture.RenderedFixture,
    models: rendered_fixture.Models,
    pki: list[dict[str, Any]],
    marker: dict[str, Any],
    warm: bool,
    retained_infrastructure: RetainedInfrastructure | None,
    workspace_storage: WorkspaceStorage | None,
) -> dict[str, Any]:
    pods = json.loads(k3s.kubectl("get", "pods", "-n", fixture.namespace, "-o", "json"))["items"]
    deployment = json.loads(k3s.kubectl("get", POSTGRES, "-n", fixture.namespace, "-o", "json"))
    replica_sets = json.loads(k3s.kubectl("get", "replicasets", "-n", fixture.namespace, "-o", "json"))["items"]
    postgres = _ready_fixture_postgres_pod(pods, replica_sets, deployment["metadata"]["uid"])
    controllers = {
        doc["metadata"]["name"]: k3s.kubectl(
            "get", "deployment", doc["metadata"]["name"], "-n", "cert-manager", "-o", "jsonpath={.metadata.uid}"
        )
        for doc in pki
        if doc["kind"] == "Deployment"
    }
    vm_controllers = retained_infrastructure.identity(k3s) if retained_infrastructure is not None else {}
    if warm and retained_infrastructure is not None and vm_controllers != marker.get("vm_controller_uids", {}):
        raise RuntimeError("retained virtualization identities changed; refusing to mark this baseline clean")
    marker["vm_controller_uids"] = vm_controllers
    if warm and controllers != marker["pki_controller_uids"]:
        raise RuntimeError("retained PKI controller identities changed; refusing to mark this baseline clean")
    marker["pki_controller_uids"] = controllers
    return {
        "outcome": "warm" if warm else "cold",
        "fingerprint": marker["fingerprint"],
        "k3s": marker["identity"],
        "namespace_uid": k3s.kubectl("get", "namespace", fixture.namespace, "-o", "jsonpath={.metadata.uid}"),
        "postgres_pod_uid": postgres["metadata"]["uid"],
        "root_certificate_uid": k3s.kubectl(
            "get", "certificate", "test-runner-root", "-n", "cert-manager", "-o", "jsonpath={.metadata.uid}"
        ),
        "root_secret_uid": k3s.kubectl(
            "get", "secret", "test-runner-root", "-n", "cert-manager", "-o", "jsonpath={.metadata.uid}"
        ),
        "collector_namespace_uid": k3s.kubectl("get", "namespace", "monitoring", "-o", "jsonpath={.metadata.uid}"),
        "pki_controller_uids": controllers,
        "vm_controller_uids": vm_controllers,
        "workspace_storage_class_uid": (
            workspace_storage.storage_class_uid(k3s) if workspace_storage is not None else None
        ),
        "layers_in_memory": fixture.runtime is rendered_fixture.EnvironmentRuntime.POD,
        "model_endpoint": models.url if isinstance(models, rendered_fixture.LocalModel) else None,
    }


def _capture_container_restarts(k3s: K3s, namespace: str, output: Path) -> None:
    """Keep termination evidence once a restarted Pod has become Ready again."""
    try:
        pods = json.loads(k3s.kubectl("get", "pods", "-n", namespace, "-o", "json", stdout_only=True, timeout=10))[
            "items"
        ]
    except (RuntimeError, OSError, subprocess.TimeoutExpired, json.JSONDecodeError) as error:
        output.write_text(f"Could not read Pod status in {namespace}: {error}\n")
        return

    log_deadline = time.monotonic() + 10
    entries = []
    for pod in pods:
        name = pod["metadata"]["name"]
        status = pod.get("status", {})
        for container in status.get("initContainerStatuses", []) + status.get("containerStatuses", []):
            terminated = container.get("lastState", {}).get("terminated")
            if terminated is None:
                continue
            container_name = container["name"]
            remaining = log_deadline - time.monotonic()
            previous = "Previous container log collection exceeded its deadline."
            if remaining > 0:
                try:
                    previous = k3s.kubectl(
                        "logs",
                        name,
                        "-n",
                        namespace,
                        "-c",
                        container_name,
                        "--previous",
                        "--tail=40",
                        check=False,
                        timeout=remaining,
                    )
                except (OSError, subprocess.TimeoutExpired) as error:
                    previous = f"Could not read previous container logs: {error}"
            entries.append(f"--- pod/{name} container {container_name} previous\n{json.dumps(terminated)}\n{previous}")
    if entries:
        output.write_text("\n".join(entries) + "\n")


@tracer.start_as_current_span("system_test.stack.baseline.clean")
def _no_environments_left(k3s: K3s, fixture: rendered_fixture.RenderedFixture) -> None:
    """Refuse to recycle a fixture whose Environments database still holds a Sandbox."""
    sandboxes = json.loads(k3s.kubectl("-n", fixture.namespace, *records_command(fixture.namespace)))
    if sandboxes:
        raise RuntimeError(f"fixture left {len(sandboxes)} Sandboxes; refusing to recycle it")


def _delete_namespaces(k3s: K3s, names: list[str], *, optional: bool = False) -> None:
    with tracer.start_as_current_span("system_test.stack.namespaces.delete", attributes={"k8s.namespace.names": names}):
        try:
            k3s.kubectl(
                "delete",
                "namespace",
                *names,
                f"--ignore-not-found={str(optional).lower()}",
                "--wait=true",
                "--timeout=60s",
                timeout=65,
            )
        except (RuntimeError, subprocess.TimeoutExpired) as error:
            # The namespace controller reports remaining resource types and finalizers
            # in status.conditions. Capture object names too, without dumping specs.
            queries = [
                (
                    "get",
                    "namespace",
                    *names,
                    "--ignore-not-found",
                    "-o",
                    "custom-columns=NAME:.metadata.name,FINALIZERS:.spec.finalizers,CONDITIONS:.status.conditions",
                ),
                *(
                    (
                        "get",
                        "pods,pvc,deployments,replicasets,jobs,services,configmaps,certificates",
                        "-n",
                        name,
                        "-o",
                        "custom-columns=KIND:.kind,NAME:.metadata.name,FINALIZERS:.metadata.finalizers",
                    )
                    for name in names
                ),
            ]
            for query in queries:
                try:
                    error.add_note(f"{query}: {k3s.kubectl(*query, timeout=3, check=False)}")
                except Exception as diagnostic:
                    error.add_note(f"namespace diagnostics failed: {diagnostic}")
            raise


def _baseline_clean(k3s: K3s, fixture: rendered_fixture.RenderedFixture) -> None:
    """Wait for fixture-owned resources to vanish, leaving only the infrastructure baseline."""
    namespaces = [doc["metadata"]["name"] for doc in fixture.objects if doc["kind"] == "Namespace"]
    if set(namespaces) != {fixture.namespace, CREDENTIALS_NAMESPACE, kubernetes_accounts_namespace(fixture.namespace)}:
        raise RuntimeError(f"unexpected fixture namespaces: {namespaces}")
    owned_pvs = [
        item["metadata"]["name"]
        for item in json.loads(k3s.kubectl("get", "pv", "-o", "json"))["items"]
        if item.get("spec", {}).get("claimRef", {}).get("namespace") in namespaces
    ]
    sampler_name = "central-sampler"
    if any(
        doc["kind"] == "Deployment"
        and doc["metadata"].get("namespace") == fixture.namespace
        and doc["metadata"]["name"] == sampler_name
        for doc in fixture.objects
    ):
        # Sampler still reads live work and releases Session ownership during drain.
        # Keep PostgreSQL and its service peers available until its Pods have exited.
        with tracer.start_as_current_span("system_test.stack.sampler.drain"):
            k3s.kubectl(
                "-n",
                fixture.namespace,
                "delete",
                f"deployment/{sampler_name}",
                "--cascade=foreground",
                "--ignore-not-found=true",
                "--wait=true",
                "--timeout=60s",
                timeout=65,
            )
    _delete_namespaces(k3s, namespaces)
    # Keep the collector available until all workload Pods have stopped. Its
    # Service and EndpointSlice can then drain alongside cluster resource cleanup.
    with ThreadPoolExecutor(max_workers=1) as pool:
        monitoring = pool.submit(contextvars.copy_context().run, _delete_namespaces, k3s, ["monitoring"], optional=True)
        _clean_cluster_resources(k3s, fixture, namespaces, owned_pvs)
        monitoring.result()
    remaining = k3s.kubectl("get", "namespace", *namespaces, "monitoring", "--ignore-not-found=true", "-o", "name")
    if remaining:
        raise RuntimeError(f"namespaces still exist after cleanup: {remaining}")


def _clean_cluster_resources(
    k3s: K3s, fixture: rendered_fixture.RenderedFixture, namespaces: list[str], owned_pvs: list[str]
) -> None:
    for name in owned_pvs:
        with tracer.start_as_current_span("system_test.stack.volume.delete", attributes={"k8s.pv.name": name}):
            k3s.kubectl("delete", "pv", name, "--ignore-not-found=true", "--wait=true", "--timeout=60s")
    certificates.cleanup_fixture_certificates(k3s.kubectl, fixture.objects, namespaces)
    cluster_objects = [
        doc for doc in fixture.objects if doc["kind"] != "Namespace" and not doc["metadata"].get("namespace")
    ]
    cluster_yaml = yaml.safe_dump_all(cluster_objects)
    k3s.kubectl("delete", "-f", "-", "--ignore-not-found=true", "--wait=true", input_text=cluster_yaml)
    # Deprecated API reads (Kyverno ClusterPolicy) emit warnings even for absent objects. Resource
    # verification must inspect stdout, while preserving stderr warnings in the test diagnostics.
    remaining = k3s.kubectl(
        "get", "-f", "-", "--ignore-not-found=true", "-o", "name", input_text=cluster_yaml, stdout_only=True
    )
    if remaining:
        raise RuntimeError(f"fixture-owned cluster resources survived cleanup: {remaining}")
    dynamic_selector = (
        "app.kubernetes.io/managed-by=agentplane-policy-controller,"
        "policy.agentplane.allegedly.works/policy-namespace=systest"
    )
    k3s.kubectl("delete", "clusterrolebindings", "-l", dynamic_selector, "--ignore-not-found=true", "--wait=true")
    if k3s.kubectl("get", "clusterrolebindings", "-l", dynamic_selector, "-o", "name"):
        raise RuntimeError("policy-controller ClusterRoleBindings survived cleanup")
    remaining_pvs = json.loads(k3s.kubectl("get", "pv", "-o", "json"))["items"]
    if any(item.get("spec", {}).get("claimRef", {}).get("namespace") in namespaces for item in remaining_pvs):
        raise RuntimeError("fixture-owned PersistentVolume survived cleanup")


def _certify_baseline(
    k3s: K3s,
    fixture: rendered_fixture.RenderedFixture,
    guest: GuestLifecycle | None,
    workspace_storage: WorkspaceStorage | None,
    marker: dict[str, Any],
    resources: contextlib.ExitStack,
    volumes: contextlib.ExitStack,
    *,
    publish_running: bool = True,
) -> int:
    with tracer.start_as_current_span("system_test.stack.resources.close"):
        resources.close()
    _no_environments_left(k3s, fixture)
    _baseline_clean(k3s, fixture)
    if guest is not None:
        guest.clean(k3s)
    if workspace_storage is not None:
        workspace_storage.clean(k3s)
    # Namespace deletion releases all VM users. A failed detach must leave the marker dirty.
    with tracer.start_as_current_span("system_test.stack.volumes.release"):
        volumes.close()
    with tracer.start_as_current_span("system_test.stack.baseline.certify"):
        marker["state"] = "clean"
        if publish_running:
            baseline.write_marker(marker)
    return workspace_storage.released_devices if workspace_storage is not None else 0


@contextlib.contextmanager
def _stop_retained_baseline_on_error(k3s: K3s, marker: dict[str, Any]) -> Iterator[None]:
    """Stop this action's retained server before per-action volumes unwind on failure."""
    try:
        yield
    except BaseException as stack_error:
        try:
            with tracer.start_as_current_span("system_test.stack.stop_retained_on_error"):
                # This checks the marker's boot ID and process start ticks before stopping anything.
                # Stop its containerd pods before the per-action raw devices are detached.
                baseline.stop_owned(k3s, marker)
        except BaseException as cleanup_error:
            logger.exception("could not stop the owned retained k3s server after stack failure")
            stack_error.add_note(f"stopping the owned retained k3s server also failed: {cleanup_error!r}")
        raise


@contextlib.contextmanager
def running_stack(
    inputs: StackInputs,
    *,
    models: rendered_fixture.Models,
    validate_vm_shutdown: Callable[[], bool],
    persist_infrastructure: bool,
    runtime_factory: RuntimeFactory | None,
) -> Iterator[Stack]:
    """Create fresh fixtures; retain infrastructure only with the executor's lifecycle permission."""
    profile_image_imports = _image_import_profiles_enabled()
    fixture = inputs.fixture
    # Virtualized suites keep image layers on disk: a 2026-10-30 tmpfs trial beside six VM guests
    # lost an executor without a reliable warm-start gain.
    uses_guest_runtime = fixture.runtime is not rendered_fixture.EnvironmentRuntime.POD
    if (fixture.runtime is rendered_fixture.EnvironmentRuntime.FIRECRACKER) and os.environ.get(
        "AGENTPLANE_K3S_REQUIRE_KVM"
    ) != "1":
        raise ValueError("the Firecracker fixture requires a KVM-enabled executor")
    cert_manager, trust_manager = pki_infrastructure.releases()
    pki_images = inputs.pki_image_layouts
    if uses_guest_runtime != (runtime_factory is not None):
        raise ValueError("VM/Firecracker deployment and lifecycle extension do not match")
    work = Path(tempfile.mkdtemp())
    runtime = runtime_factory(work) if runtime_factory is not None else None
    stopped_baseline = runtime.stopped_baseline if runtime is not None else None
    persist_infrastructure = persist_infrastructure or stopped_baseline is not None
    guest = runtime.guest if runtime is not None else None
    runtime_setup = runtime.runtime_setup if runtime is not None else None
    retained_infrastructure = runtime.retained_infrastructure if runtime is not None else None
    workspace_storage = runtime.workspace_storage if runtime is not None else None
    baseline_resources = retained_infrastructure.resources if retained_infrastructure is not None else []
    guest_setup_objects = runtime_setup.setup_objects if runtime_setup is not None else []
    infrastructure_images = inputs.vm_image_layouts
    guest_setup_image_references = _runtime_images(guest_setup_objects)
    if missing := guest_setup_image_references - infrastructure_images.keys():
        raise ValueError(f"Guest runtime workloads lack OCI layouts for: {sorted(missing)}")
    fixture_images = inputs.image_layouts
    guest_images = inputs.guest_image_layouts
    if uses_guest_runtime != bool(guest_images):
        raise ValueError("VM/Firecracker deployment and guest image inputs do not match")
    staged_guest_root = guest_root.staged_disk()
    if guest_root.referenced_by(fixture.objects) != (staged_guest_root is not None):
        raise ValueError(f"guest root host disk and its staged image do not match: {staged_guest_root=}")
    for objects, images in [
        (cert_manager + trust_manager, pki_images),
        (baseline_resources + guest_setup_objects, infrastructure_images),
    ]:
        if missing := _runtime_images(objects) - images.keys():
            raise ValueError(f"Infrastructure workloads lack OCI layouts for: {sorted(missing)}")

    k3s = K3s(work, inputs.binary)
    with (
        baseline.invalidate_snapshot_on_action_error(enabled=persist_infrastructure),
        contextlib.ExitStack() as work_cleanup,
        contextlib.ExitStack() as trace_cleanup,
        contextlib.ExitStack() as block_cleanup,
        contextlib.ExitStack() as retained_cleanup,
        contextlib.ExitStack() as cleanup,
    ):
        with tracer.start_as_current_span("system_test.stack.setup") as setup:
            traces = trace_cleanup.enter_context(
                process_traces.ProcessTraces(k3s.node_ip, undeclared_outputs_dir() / "process-spans.jsonl")
            )
            if staged_guest_root is not None:
                # Registered before k3s so it unmounts only after k3s and its VMs are gone.
                work_cleanup.enter_context(guest_root.mounted(staged_guest_root))
            # A VM stack's layers would leave too little memory for its guests (README § Image layers in memory).
            baseline_warm = False
            if persist_infrastructure:
                fingerprint = baseline.fingerprint(
                    inputs.binary,
                    cert_manager
                    + trust_manager
                    + baseline_resources
                    + (retained_infrastructure.baseline_objects() if retained_infrastructure is not None else []),
                    pki_images | infrastructure_images,
                    layers_in_memory=not uses_guest_runtime,
                    helpers={
                        "certificates.py": Path(certificates.__file__),
                        **(retained_infrastructure.baseline_helpers() if retained_infrastructure is not None else {}),
                    },
                )
                if stopped_baseline is not None:
                    baseline_marker, baseline_warm = retained_cleanup.enter_context(stopped_baseline(k3s, fingerprint))
                else:
                    # A retained daemon writes outside this action's outputs, even on cold start.
                    trace_cleanup.callback(baseline.capture_retained_logs, k3s.data_dir, undeclared_outputs_dir())
                    k3s, baseline_marker, baseline_warm = baseline.open_baseline(
                        inputs.binary, fingerprint, layers_in_memory=not uses_guest_runtime
                    )
                    retained_cleanup.enter_context(_stop_retained_baseline_on_error(k3s, baseline_marker))
            else:
                # An executor can restore a retained snapshot even when this action opts out.
                # Stop its exact owned server before resetting the ordinary stack's state.
                baseline.stop_previous()
                process = k3s.start(
                    layers_in_memory=not uses_guest_runtime,
                    preserve_image_store=k3s.image_store_is_retainable(),
                    database_in_memory=(fixture.runtime is rendered_fixture.EnvironmentRuntime.FIRECRACKER),
                    metadata_in_memory=(
                        fixture.runtime is rendered_fixture.EnvironmentRuntime.KUBEVIRT
                        and os.environ.get("AGENTPLANE_K3S_EXECUTOR_PERSISTENCE") == "1"
                    ),
                )
                cleanup.callback(k3s.stop, process)
            setup.add_event("node Ready")
            k3s.report_storage("before-import")
            cleanup.callback(k3s.report_storage, "final")
            cleanup.enter_context(k3s.sample_working_sets())
            cluster = Cluster(
                kubeconfig=k3s.kubeconfig, namespace=fixture.namespace, kubectl_command=(str(k3s.binary), "kubectl")
            )

            def remove_work() -> None:
                if workspace_storage is None or workspace_storage.closed:
                    shutil.rmtree(work, ignore_errors=True)
                else:
                    logger.error("preserving %s because a fixture loop device did not detach", work)

            work_cleanup.callback(remove_work)
            if workspace_storage is not None:
                block_cleanup.enter_context(workspace_storage)
            with tracer.start_as_current_span("system_test.collector.expose"):
                k3s.kubectl(
                    "apply",
                    "-f",
                    "-",
                    input_text=yaml.safe_dump_all(process_traces.collector_objects(k3s.node_ip, traces)),
                )
            setup.add_event("trace collector ready")
            ca_cert, ca_key = _openssl_ca(work)
            cluster_ca = Path(k3s.data_dir / "server/tls/server-ca.crt").read_text()
            system_roots = Path("/etc/ssl/certs/ca-certificates.crt").read_text()
            operator_tokens = OperatorTokens(fixture.operator_tokens) if fixture.operator_tokens is not None else None
            with tracer.start_as_current_span("system_test.fixture.configure"):
                fixture = rendered_fixture.fill(
                    fixture,
                    rendered_fixture.RuntimeInputs(
                        ca_cert=ca_cert, ca_key=ca_key, system_roots=system_roots, cluster_ca=cluster_ca
                    ),
                    models,
                    operator_tokens.public_key if operator_tokens is not None else None,
                )
                if guest is not None:
                    guest.configure(fixture.objects)
            deployment_images = _deployment_images(fixture.objects)
            if used := deployment_images & guest_images.keys():
                raise ValueError(f"Guest images are used by Deployments: {sorted(used)}")
            if missing := deployment_images - fixture_images.keys():
                raise ValueError(f"Fixture workloads lack OCI layouts for: {sorted(missing)}")
            install_baseline = not baseline_warm
            # Templates do not start Pods when published. Overlap their private container images
            # with Deployment startup, keeping cold Firecracker disk unpack ahead of workload writes.
            template_images = _pod_template_images(fixture.objects) if runtime is None else set()
            if install_baseline and fixture.runtime is rendered_fixture.EnvironmentRuntime.FIRECRACKER:
                template_images = _firecracker_container_images(fixture.objects)
            deferred_images = {
                image: layout
                for image, layout in (fixture_images | guest_images).items()
                if image in template_images and image not in deployment_images
            }
            startup_images = {image: layout for image, layout in fixture_images.items() if image not in deferred_images}
            startup_guest_images = {
                image: layout for image, layout in guest_images.items() if image not in deferred_images
            }
            # Namespaces first, then CRD-backed and the rest; one apply tolerates ordering within a kind only.
            namespaces = [d for d in fixture.objects if d["kind"] == "Namespace"]
            # Records the Crossplane provider would write; the fixture seeds them through the services.
            policy_kinds = {"EgressCredential", "PolicySet", "PolicyBinding"}
            policies = [d for d in fixture.objects if d["kind"] in policy_kinds]
            templates = [d for d in fixture.objects if d["kind"] == "EnvironmentTemplate"]
            bundles = [d for d in fixture.objects if d["kind"] == "Bundle"]
            rest = [
                d
                for d in fixture.objects
                if d["kind"] not in {"Namespace", "EnvironmentTemplate", "Bundle", *policy_kinds}
            ]
            # PostgreSQL can initialize during service imports. Derive its images from the
            # rendered Pod, including init containers and image volumes. Guest stacks retain
            # their existing deployment and disk unpack order.
            early, later = _pod_bootstrap(rest, fixture.namespace) if runtime is None else ([], rest)
            bootstrap_images = {image: startup_images.pop(image) for image in sorted(_deployment_images(early))}
            # A later group may already have an ID alias while CRI is still publishing its tag.
            # Register every current runfile image before any of the import-group sweeps.
            declared_images = pki_images | infrastructure_images | fixture_images | guest_images
            k3s.protect_image_layouts(declared_images)
            # A recycled node can hold another stack's images, e.g. the MCP fixtures on a Pod stack.
            k3s.remove_undeclared_fixture_images(declared_images.keys())
            import_profiles: list[baseline.ContainerdProfileCapture] = []
            if guest_images and install_baseline:
                # Start before the first cold import; the setup span events below delimit the whole
                # serial import envelope, including the pki/startup/guest/deferred groups.
                import_profiles = _start_containerd_import_profiles(
                    k3s, cleanup, enabled=profile_image_imports, cold_baseline=True
                )
            image_import_start_event = "image import queue started"
            image_import_end_event = "image import queue finished"
            image_import_start_unix_ns = time.time_ns()
            setup.add_event(image_import_start_event)
            for profile in import_profiles:
                profile.record_phase_start(image_import_start_unix_ns, image_import_start_event)
            if install_baseline:
                k3s.import_images(infrastructure_images)
            elif guest_setup_image_references:
                k3s.import_images({image: infrastructure_images[image] for image in guest_setup_image_references})
            cleanup.callback(certificates.report, k3s.kubectl, cert_manager + trust_manager)

            def prepare_virtualization(infrastructure: RetainedInfrastructure) -> None:
                if install_baseline:
                    infrastructure.install(k3s)
                    setup.add_event("KubeVirt and Kyverno applied")
                infrastructure.wait_for_apis(k3s)

            # KubeVirt and Kyverno use the infrastructure images imported above. Their CRDs
            # and webhook can start during PKI setup. Keep imports serial for blob deduplication
            # and join both workers before k3s teardown, including on setup failure.
            with (
                ThreadPoolExecutor(max_workers=1, thread_name_prefix="image-import") as importing,
                ThreadPoolExecutor(max_workers=1, thread_name_prefix="virtualization") as virtualization,
            ):
                pki_import = (
                    importing.submit(contextvars.copy_context().run, k3s.import_images, pki_images)
                    if install_baseline
                    else None
                )
                apis = (
                    virtualization.submit(
                        contextvars.copy_context().run, prepare_virtualization, retained_infrastructure
                    )
                    if retained_infrastructure is not None
                    else None
                )
                if runtime_setup is not None:
                    runtime_setup.install(k3s)
                # Applying a workload before its image is imported would pull it from the registry.
                if pki_import is not None:
                    pki_import.result()
                bootstrap_import = (
                    importing.submit(contextvars.copy_context().run, k3s.import_images, bootstrap_images)
                    if bootstrap_images
                    else None
                )
                fixture_import = importing.submit(contextvars.copy_context().run, k3s.import_images, startup_images)
                pki_infrastructure.prepare(k3s.kubectl, cert_manager, trust_manager, warm=baseline_warm)
                setup.add_event("cert-manager and trust-manager ready")
                if bootstrap_import is not None:
                    bootstrap_import.result()
                guest_import = None
                if guest_images:
                    fixture_import.result()
                    setup.add_event("fixture images imported")
                    if not install_baseline:
                        # Sampling overlaps the VM root image import and joins at fixture teardown.
                        _start_containerd_import_profiles(
                            k3s, cleanup, enabled=profile_image_imports, cold_baseline=False
                        )
                    guest_import = importing.submit(
                        contextvars.copy_context().run, k3s.import_images, startup_guest_images
                    )
                deferred_import = (
                    importing.submit(contextvars.copy_context().run, k3s.import_images, deferred_images)
                    if deferred_images
                    else None
                )
                if guest_import is not None and fixture.runtime is rendered_fixture.EnvironmentRuntime.FIRECRACKER:
                    # The raw boot disk's cold unpack competes with PostgreSQL initialization and
                    # k3s SQLite writes on the KVM worker. Finish it before starting app workloads.
                    guest_import.result()
                if apis is not None:
                    apis.result()
                if runtime_setup is not None:
                    runtime_setup.wait_for_apis(k3s)
                setup.add_event("APIs ready")
                with tracer.start_as_current_span("system_test.manifests.apply"):
                    k3s.kubectl("apply", "-f", "-", input_text=yaml.safe_dump_all(namespaces))
                    if workspace_storage is not None:
                        cleanup.enter_context(workspace_storage.provisioning(cluster))
                        setup.add_event("workspace provisioner ready")
                    pki_infrastructure.apply_bundles(k3s.kubectl, bundles)
                    workloads = rest
                    if not guest_images:
                        # On a cache hit avoid a second kubectl invocation. Always join the
                        # importer before submitting any remaining image consumers.
                        if bootstrap_images and not fixture_import.done():
                            with tracer.start_as_current_span("system_test.manifests.bootstrap"):
                                print(
                                    "bootstrap:", k3s.kubectl("apply", "-f", "-", input_text=yaml.safe_dump_all(early))
                                )
                            workloads = later
                        fixture_import.result()
                        setup.add_event("service images imported" if deferred_images else "images imported")
                    if workloads:
                        print("apply:", k3s.kubectl("apply", "-f", "-", input_text=yaml.safe_dump_all(workloads)))
                    logger.info("applied %s objects", len(rest))
                    setup.add_event("manifests applied")
                certificates.wait_for_issuance(
                    k3s.kubectl, ("cluster-internal-ca-bundle", "agentplane-workload-ca-bundle")
                )
                setup.add_event("workload CA issued and trust distributed")
                # Guest images serve Sandboxes created after stack readiness, so they can import during apply.
                if guest_import is not None:
                    guest_import.result()
                    if deferred_import is None:
                        setup.add_event("images imported")
                deployments = [f"deployment/{d['metadata']['name']}" for d in rest if d["kind"] == "Deployment"]
                with tracer.start_as_current_span("system_test.deployment.ready"):
                    # One kubectl startup for the whole fixture, with a wall-clock
                    # bound even if kubectl grants each resource its own timeout.
                    try:
                        k3s.kubectl(
                            "wait",
                            "--for=condition=Available",
                            *deployments,
                            "-n",
                            fixture.namespace,
                            f"--timeout={DEPLOY_TIMEOUT_SECONDS}s",
                            timeout=DEPLOY_TIMEOUT_SECONDS + 5,
                        )
                    except (RuntimeError, subprocess.TimeoutExpired) as error:
                        try:
                            print(k3s.report(fixture.namespace))
                        except Exception as diagnostic:
                            error.add_note(f"deployment diagnostics failed: {diagnostic}")
                        raise
                setup.add_event("Deployments Available")
                asyncio.run(_seed_policies(cluster, policies))
                asyncio.run(_seed_templates(cluster, templates))
                if deferred_import is not None:
                    deferred_import.result()
                    setup.add_event("images imported")
            image_import_end_unix_ns = time.time_ns()
            setup.add_event(image_import_end_event)
            for profile in import_profiles:
                profile.record_phase_end(image_import_end_unix_ns, image_import_end_event)
            if retained_infrastructure is not None:
                retained_infrastructure.wait_until_ready(k3s)
                setup.add_event("KubeVirt and Kyverno ready")
            if runtime_setup is not None:
                runtime_setup.wait_until_ready(k3s)
                setup.add_event("guest runtime ready")
            _resolve_on_node(k3s, fixture)
            token = operator_tokens.mint(lifetime=OPERATOR_TOKEN_LIFETIME) if operator_tokens is not None else None
            if (fixture.app_origin is None) != (token is None):
                raise ValueError(f"{fixture.app_origin=} does not match {token is None=}")
            print("memory:", run("free", "-m"))
            setup.add_event("stack ready")
            if guest is not None:
                cleanup.enter_context(guest.capture(k3s, fixture.namespace, validate_vm_shutdown))
        persistence_output = undeclared_outputs_dir() / "persistence-suite.json"
        if persist_infrastructure:
            persistence_evidence = _baseline_evidence(
                k3s,
                fixture,
                models,
                cert_manager + trust_manager,
                baseline_marker,
                baseline_warm,
                retained_infrastructure,
                workspace_storage,
            )
            persistence_output.write_text(json.dumps(persistence_evidence))
        try:
            yield Stack(k3s=k3s, cluster=cluster, base_url=fixture.app_origin, token=token)
        finally:
            with tracer.start_as_current_span("system_test.stack.container_restarts"):
                try:
                    _capture_container_restarts(k3s, fixture.namespace, undeclared_outputs_dir() / "k3s-restarts.txt")
                except OSError:
                    logger.exception("Could not write k3s container restart evidence")
        with tracer.start_as_current_span("system_test.stack.diagnostics"):
            print(k3s.report(fixture.namespace))
            if guest is not None:
                (undeclared_outputs_dir() / "vm-sandboxes.txt").write_text(guest.report(k3s, fixture.namespace))
        if persist_infrastructure:
            # Stop the provisioner, forwards, profilers and guest log capture first. Their checks
            # must pass before we can certify the baseline, while the API and retained node stay live.
            with tracer.start_as_current_span("system_test.stack.cleanup"):
                released_devices = _certify_baseline(
                    k3s,
                    fixture,
                    guest,
                    workspace_storage,
                    baseline_marker,
                    cleanup,
                    block_cleanup,
                    publish_running=stopped_baseline is None,
                )
                persistence_evidence["workspace_loop_devices_released"] = released_devices
                persistence_evidence["cleanup"] = "complete"
                persistence_output.write_text(json.dumps(persistence_evidence))
                with tracer.start_as_current_span("system_test.stack.traces.close"):
                    trace_cleanup.close()
