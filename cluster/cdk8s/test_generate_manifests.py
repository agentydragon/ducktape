"""Pinning tests for the cdk8s manifest generators.

The generated-output snapshot (STYLE.md § Testing) over every file the generator writes:
the committed files are the source of truth, and regeneration must reproduce them exactly.
`GENERATED_ROOT` is closed in the other direction too, so a hand-added or stale file there
fails; generated files beside hand-written ones under `HAND_WRITTEN_ROOT` or `PARKED_ROOT`
are pinned only one way.
"""

import os
from difflib import unified_diff
from pathlib import Path
from typing import Any
from urllib.parse import urlsplit

import pygohcl
import pytest
import pytest_bazel
import yaml
from python.runfiles import Runfiles

from cluster.cdk8s.manifest_roots import GENERATED_ROOT, HAND_WRITTEN_ROOT, PARKED_ROOT
from cluster.cdk8s.namespace_access import NAMESPACE_DIAGNOSTICS
from cluster.cdk8s.testing.manifests import find_resource
from devinfra.testing.undeclared_outputs import undeclared_outputs_dir

type ManifestsByPath = dict[Path, list[dict[str, Any]]]

_REGENERATE = "regenerate with `bb run //cluster/cdk8s:generate_manifests` and commit the result"


def _files(root: Path) -> set[str]:
    return {path.relative_to(root).as_posix() for path in root.rglob("*") if path.is_file()}


@pytest.fixture(scope="module")
def generated(runfiles: Runfiles) -> Path:
    root_path = runfiles.Rlocation(os.environ["GENERATED_MANIFESTS_RLOCATION"])
    assert root_path is not None
    return Path(root_path)


@pytest.fixture(scope="module")
def manifests_by_path(generated: Path) -> ManifestsByPath:
    """cdk8s resource documents by repository-relative path, including parked charts."""
    return {
        path.relative_to(generated): [
            doc for doc in yaml.load_all(path.read_text(), Loader=yaml.CSafeLoader) if isinstance(doc, dict)
        ]
        for path in generated.rglob("*.k8s.yaml")
    }


@pytest.fixture(scope="module")
def active_manifests_by_path(manifests_by_path: ManifestsByPath) -> ManifestsByPath:
    """Files written by cdk8s into the active Flux roots."""
    return {
        path: docs
        for path, docs in manifests_by_path.items()
        if path.is_relative_to(GENERATED_ROOT) or path.is_relative_to(HAND_WRITTEN_ROOT)
    }


@pytest.fixture(scope="module")
def documents(active_manifests_by_path: ManifestsByPath) -> list[dict[str, Any]]:
    return [doc for docs in active_manifests_by_path.values() for doc in docs]


def test_home_switch_runner_can_use_both_home_zones(documents: list[dict[str, Any]]) -> None:
    runner = find_resource(documents, "Terraform", "home-switch")["spec"]["runnerPodTemplate"]["spec"]
    assert "nodeSelector" not in runner
    terms = runner["affinity"]["nodeAffinity"]["requiredDuringSchedulingIgnoredDuringExecution"]["nodeSelectorTerms"]
    assert terms == [
        {
            "matchExpressions": [
                {"key": "topology.kubernetes.io/zone", "operator": "In", "values": ["home-lan", "atlas"]}
            ]
        }
    ]


def test_gaffer_archive_reads_app_ids_and_signing_key_from_same_secret(documents: list[dict[str, Any]]) -> None:
    name = "gaffer-private-archive"
    generator = find_resource(documents, "GithubAccessToken", name)
    reconciler = find_resource(documents, "Kustomization", name)
    key = generator["spec"]["auth"]["privateKey"]["secretRef"]
    assert reconciler["metadata"]["namespace"] == generator["metadata"]["namespace"]
    assert reconciler["spec"]["postBuild"]["substituteFrom"] == [{"kind": "Secret", "name": key["name"]}]


def test_gitops_variables_match_the_module(documents: list[dict[str, Any]], checkout: Path) -> None:
    """OpenTofu warns on unknown variables and can silently use an optional input's default."""
    for obj in documents:
        if obj["kind"] == "Workspace" and obj["apiVersion"].startswith("opentofu.upbound.io/"):
            params = obj["spec"]["forProvider"]
            source = params["module"]
            supplied = {entry["key"] for entry in params.get("vars", [])}
        elif obj["kind"] == "Terraform" and obj["spec"]["path"].removeprefix("./").startswith("tf/gitops/"):
            spec = obj["spec"]
            source = (checkout / spec["path"] / "variables.tf").read_text()
            supplied = {entry["name"] for entry in spec.get("vars", [])}
        else:
            continue
        declared = pygohcl.loads(source).get("variable", {})
        required = {name for name, declaration in declared.items() if "default" not in declaration}
        assert required <= supplied <= declared.keys(), obj["metadata"]["name"]


def test_auto_vpa_namespaces_declare_a_resource_policy(documents: list[dict[str, Any]], checkout: Path) -> None:
    # Parked third-party applications keep their hand-written manifests. Check those too,
    # so reviving one does not silently lose the default when the admission rule is retired.
    parked = [
        doc
        for path in (checkout / PARKED_ROOT).rglob("*.yaml")
        for doc in yaml.load_all(path.read_text(), Loader=yaml.CSafeLoader)
        if isinstance(doc, dict)
    ]
    namespaces = [
        doc
        for doc in [*documents, *parked]
        if doc.get("kind") == "Namespace"
        and doc.get("metadata", {}).get("labels", {}).get("goldilocks.fairwinds.com/vpa-update-mode") == "auto"
    ]
    assert namespaces
    missing = [
        doc["metadata"]["name"]
        for doc in namespaces
        if "goldilocks.fairwinds.com/vpa-resource-policy" not in doc["metadata"].get("annotations", {})
    ]
    assert not missing, f"auto VPA namespaces missing a resource policy: {missing}"


@pytest.fixture(scope="module")
def worker_pool(documents: list[dict[str, Any]]) -> dict[str, Any]:
    return find_resource(documents, "VirtualMachinePool", "buildbuddy-kvm-worker", namespace="buildbuddy-executor")


def test_goldilocks_cnpg_access_is_namespace_scoped(documents: list[dict[str, Any]]) -> None:
    """One list-only grant per managed database namespace, regardless of Cluster count."""
    databases = {
        doc["metadata"]["namespace"]
        for doc in documents
        if doc["kind"] == "Cluster" and doc["apiVersion"].startswith("postgresql.cnpg.io/")
    }
    disabled = {
        doc["metadata"]["name"]
        for doc in documents
        if doc["kind"] == "Namespace"
        and doc["metadata"].get("labels", {}).get("goldilocks.fairwinds.com/enabled") == "false"
    }
    managed = databases - disabled
    assert managed
    name = "goldilocks-cnpg"
    grants = [doc for doc in documents if doc.get("metadata", {}).get("name") == name]
    assert sorted((doc["metadata"]["namespace"], doc["kind"]) for doc in grants) == sorted(
        (ns, kind) for ns in managed for kind in ("Role", "RoleBinding")
    )
    for namespace in managed:
        binding = find_resource(grants, "RoleBinding", name, namespace=namespace)
        assert binding["subjects"] == [
            {"apiGroup": "", "kind": "ServiceAccount", "name": "goldilocks-controller", "namespace": "goldilocks"}
        ]
        assert binding["roleRef"] == {"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": name}
        role = find_resource(grants, "Role", name, namespace=namespace)
        assert role["rules"] == [{"apiGroups": ["postgresql.cnpg.io"], "resources": ["clusters"], "verbs": ["list"]}]


def test_goldilocks_worker_access_is_list_only(documents: list[dict[str, Any]], worker_pool: dict[str, Any]) -> None:
    """Only the controller may use this namespace-local grant to follow worker pod owners."""
    namespace = worker_pool["metadata"]["namespace"]
    binding = find_resource(documents, "RoleBinding", "goldilocks-controller", namespace=namespace)
    assert binding["subjects"] == [
        {"apiGroup": "", "kind": "ServiceAccount", "name": "goldilocks-controller", "namespace": "goldilocks"}
    ]
    assert binding["roleRef"]["kind"] == "Role"
    role = find_resource(documents, "Role", binding["roleRef"]["name"], namespace=namespace)
    assert all(rule["verbs"] == ["list"] for rule in role["rules"])
    assert {
        (group, resource) for rule in role["rules"] for group in rule["apiGroups"] for resource in rule["resources"]
    } == {
        ("kubevirt.io", "virtualmachineinstances"),
        ("kubevirt.io", "virtualmachines"),
        ("pool.kubevirt.io", "virtualmachinepools"),
        ("", "persistentvolumeclaims"),
        ("cdi.kubevirt.io", "datavolumes"),
    }


def test_kvm_worker_pool_members_are_selected_fenced_and_given_their_own_ssd_disk(
    documents: list[dict[str, Any]], worker_pool: dict[str, Any]
) -> None:
    # /scale cannot read the pool if replicas is absent, even though its controller defaults to one.
    assert "replicas" in worker_pool["spec"]
    name = worker_pool["metadata"]["name"]
    namespace = worker_pool["metadata"]["namespace"]
    scaler = find_resource(documents, "ScaledObject", name, namespace=namespace)
    target = scaler["spec"]["scaleTargetRef"]
    assert target == {"apiVersion": worker_pool["apiVersion"], "kind": worker_pool["kind"], "name": name}
    group, version = target["apiVersion"].split("/", 1)
    flux = find_resource(documents, "Kustomization", name)
    assert flux["spec"]["ignore"] == [
        {
            "paths": ["/spec/replicas"],
            "target": {
                "group": group,
                "version": version,
                "kind": target["kind"],
                "name": name,
                "namespace": namespace,
            },
        }
    ]
    template = worker_pool["spec"]["virtualMachineTemplate"]
    labels = worker_pool["spec"]["selector"]["matchLabels"]
    # A template change must not replace every worker at once, which would leave the pool without an executor.
    assert worker_pool["spec"]["maxUnavailable"] == 1
    assert labels.items() <= template["metadata"]["labels"].items()
    assert labels.items() <= template["spec"]["template"]["metadata"]["labels"].items()
    guest = template["spec"]["template"]["spec"]
    # Wyrm2 is outside the OVH region, but workers still require nested virtualization.
    assert "topology.kubernetes.io/region" not in guest.get("nodeSelector", {})
    # A member is ready only once its executor has registered; the readiness endpoint is the executor's own.
    probe = guest["readinessProbe"]["httpGet"]
    assert probe["path"] == "/readyz"
    assert {"name": "server-type", "value": "buildbuddy-executor"} in probe["httpHeaders"]
    (work,) = template["spec"]["dataVolumeTemplates"]
    storage = work["spec"]["storage"]
    assert storage["storageClassName"] == "piraeus-ssd-local-delete"
    assert storage["volumeMode"] == "Filesystem"
    (disk_volume,) = [volume for volume in guest["volumes"] if volume["name"] == "work"]
    assert disk_volume["dataVolume"]["name"] == work["metadata"]["name"]
    # The egress fence selects pool members by the shared worker label.
    fence = next(
        doc
        for doc in documents
        if doc["kind"] == "CiliumNetworkPolicy"
        and doc["metadata"]["name"].startswith("buildbuddy-kvm-worker")
        and doc["spec"]["endpointSelector"]["matchLabels"] == labels
    )["spec"]
    assert fence["egress"], fence
    assert all(not rule.get("toEntities") and not rule.get("toCIDR") for rule in fence["egress"])


def test_kvm_worker_metrics_are_monitored_and_ingress_is_isolated(
    documents: list[dict[str, Any]], worker_pool: dict[str, Any]
) -> None:
    service = find_resource(documents, "Service", "buildbuddy-kvm-worker-metrics")
    monitor = find_resource(documents, "ServiceMonitor", "buildbuddy-kvm-worker")
    ports = {port["name"]: port for port in service["spec"]["ports"]}
    pod_labels = worker_pool["spec"]["virtualMachineTemplate"]["spec"]["template"]["metadata"]["labels"]
    assert service["spec"]["selector"].items() <= pod_labels.items()
    assert monitor["spec"]["selector"]["matchLabels"].items() <= service["metadata"]["labels"].items()
    assert {endpoint["port"] for endpoint in monitor["spec"]["endpoints"]} == ports.keys()
    for policy in (
        doc["spec"]
        for doc in documents
        if doc["kind"] == "CiliumNetworkPolicy"
        and doc["metadata"].get("namespace") == worker_pool["metadata"]["namespace"]
        and doc["metadata"]["name"].startswith("buildbuddy-kvm-worker")
    ):
        # Isolated: only the local host, where node-local Alloy runs, reaches the workers.
        assert policy["ingress"] == [{}]


def test_kvm_worker_keeps_privileged_actions_inside_the_guest(
    documents: list[dict[str, Any]], worker_pool: dict[str, Any]
) -> None:
    worker = worker_pool["spec"]["virtualMachineTemplate"]["spec"]
    guest = worker["template"]["spec"]
    assert worker["runStrategy"] == "Always"
    kubevirt = next(doc["spec"] for doc in documents if doc["kind"] == "KubeVirt")
    control_plane_toleration = {
        "key": "node-role.kubernetes.io/control-plane",
        "operator": "Exists",
        "effect": "NoSchedule",
    }
    assert control_plane_toleration in guest["tolerations"]
    assert control_plane_toleration in kubevirt["infra"]["nodePlacement"]["tolerations"]
    assert "kubernetes.io/hostname" not in kubevirt["infra"]["nodePlacement"].get("nodeSelector", {})
    workload_placement = kubevirt["workloads"]["nodePlacement"]
    assert control_plane_toleration in workload_placement["tolerations"]
    assert not workload_placement.get("nodeSelector")
    assert not workload_placement.get("affinity")
    assert guest["domain"]["cpu"]["model"] == "host-passthrough"
    features = {f["name"] for f in guest["domain"]["cpu"]["features"] if f["policy"] == "optional"}
    assert features == {"svm", "vmx"}
    terms = guest["affinity"]["nodeAffinity"]["requiredDuringSchedulingIgnoredDuringExecution"]["nodeSelectorTerms"]
    # Separate terms are alternatives: Intel or AMD, never both on the same host.
    assert len(terms) == len(features)
    for feature in features:
        assert {
            "matchExpressions": [
                {"key": f"cpu-feature.node.kubevirt.io/{feature}", "operator": "In", "values": ["true"]}
            ]
        } in terms
    assert not guest["domain"]["devices"].get("hostDevices")
    assert not guest["domain"]["devices"].get("gpus")
    assert not any("hostDisk" in volume or "serviceAccount" in volume for volume in guest["volumes"])
    # These serials are the prebuilt guest's mount/credential contract.
    disks = {disk.get("serial"): disk["name"] for disk in guest["domain"]["devices"]["disks"]}
    volumes = {volume["name"]: volume for volume in guest["volumes"]}
    assert volumes[disks["bbkey"]]["secret"]["secretName"] == "buildbuddy-api-key"
    assert "dataVolume" in volumes[disks["work"]]
    # Runtime bootstrap belongs in the immutable image; inline cloud-init could
    # reintroduce package downloads or a configuration reboot during scale-up.
    assert not any("cloudInitNoCloud" in volume for volume in guest["volumes"])
    config_map = find_resource(documents, "ConfigMap", "buildbuddy-kvm-worker")
    assert volumes[disks["bbconfig"]]["configMap"]["name"] == config_map["metadata"]["name"]


@pytest.fixture(scope="module")
def checkout(runfiles: Runfiles) -> Path:
    """The runfiles tree, which holds each committed file the data deps package at its repo path."""
    return Path(str(runfiles.root() / "ducktape/MODULE.bazel")).parent


def test_committed_generated_files_match_the_generator(generated: Path, checkout: Path) -> None:
    """Generated output need not be committed: Flux deploys CI's render (cluster/rendered/README.md).
    A file that is committed all the same has a reader in the checkout, so it must not go stale."""
    generated_files = _files(generated)
    stale: list[str] = []
    patch: list[str] = []
    for relative in sorted(generated_files):
        committed_path = checkout / relative
        if not committed_path.is_file():
            continue
        before = committed_path.read_text(newline="")
        after = (generated / relative).read_text(newline="")
        if before == after:
            continue
        stale.append(relative)
        patch.extend(
            unified_diff(
                before.splitlines(keepends=True),
                after.splitlines(keepends=True),
                fromfile=f"a/{relative}",
                tofile=f"b/{relative}",
            )
        )
    # CI uses the pinned generator, so its diff can be applied directly to repair drift.
    if patch:
        (undeclared_outputs_dir() / "generated-manifests.patch").write_text("".join(patch))

    committed = {f"{GENERATED_ROOT}/{relative}" for relative in _files(checkout / GENERATED_ROOT)}
    extra = sorted(committed - generated_files)

    failures = []
    if stale:
        failures.append(f"Stale ({_REGENERATE}):\n" + "\n".join(stale))
    if extra:
        failures.append(
            f"Committed under {GENERATED_ROOT} but not written by the generator; delete it, or keep a "
            "directory holding a hand-written file whole under the hand-written root:\n" + "\n".join(extra)
        )

    assert not failures, "\n\n".join(failures)


def test_tofu_state_cnpg_uses_the_runner_database_and_credentials(documents: list[dict[str, Any]]) -> None:
    """CNPG uses initdb for metrics and password sync even on an initialized cluster."""
    runner = find_resource(documents, "Terraform", "home-switch")["spec"]
    backend = pygohcl.loads(runner["backendConfig"]["customConfiguration"])["backend"]["pg"]
    connection = urlsplit(backend["conn_str"])
    env = runner["runnerPodTemplate"]["spec"]["env"]
    password = next(var for var in env if var["name"] == "PGPASSWORD")["valueFrom"]["secretKeyRef"]

    spec = find_resource(documents, "Cluster", "tofu-state-db-ovh", namespace="tofu-state")["spec"]
    initdb = spec["bootstrap"]["initdb"]
    assert initdb["database"] == connection.path.removeprefix("/")
    assert initdb["owner"] == connection.username
    assert initdb["secret"]["name"] == password["name"]
    assert all(role["name"] != initdb["owner"] for role in spec.get("managed", {}).get("roles", []))


def test_gitops_roots_have_distinct_opentofu_state(documents: list[dict[str, Any]]) -> None:
    """Two reconcilers of the same PostgreSQL state can undo each other's applies."""
    configs = {
        doc["metadata"]["name"]: doc["spec"]
        for doc in documents
        if doc.get("apiVersion") == "opentofu.upbound.io/v1beta1" and doc["kind"] == "ProviderConfig"
    }
    owners: dict[tuple[str, str, str], str] = {}
    for doc in documents:
        spec = doc.get("spec", {})
        if doc.get("apiVersion") == "opentofu.upbound.io/v1beta1" and doc["kind"] == "Workspace":
            if not {"Create", "Update", "Delete", "*"}.intersection(spec.get("managementPolicies", ["*"])):
                continue
            config = configs[spec["providerConfigRef"]["name"]]
            backend = pygohcl.loads(config["backendFile"])
            workspace = doc["metadata"]["annotations"]["crossplane.io/external-name"]
        elif doc.get("apiVersion") == "infra.contrib.fluxcd.io/v1alpha2" and doc["kind"] == "Terraform":
            if spec.get("planOnly"):
                continue
            backend = pygohcl.loads(spec["backendConfig"]["customConfiguration"])["backend"]["pg"]
            workspace = spec.get("workspace", "default")
        else:
            continue
        state = (backend["conn_str"], backend["schema_name"], workspace)
        owner = f"{doc['kind']}/{doc['metadata']['name']}"
        assert state not in owners, f"{owner} and {owners[state]} both manage {state[1]}/{workspace}"
        owners[state] = owner


def test_litellm_crossplane_keys_are_published_once_each(documents: list[dict[str, Any]]) -> None:
    keys = {
        doc["spec"]["forProvider"]["keyAlias"]: doc
        for doc in documents
        if doc.get("apiVersion") == "litellm.m.crossplane.io/v1alpha1" and doc.get("kind") == "Key"
    }
    assert keys
    assert len(keys) == sum(
        doc.get("apiVersion") == "litellm.m.crossplane.io/v1alpha1" and doc.get("kind") == "Key" for doc in documents
    )
    published_key_secrets = [
        doc
        for doc in documents
        if doc.get("kind") == "ExternalSecret"
        and any(
            data.get("remoteRef", {}).get("key", "").startswith("litellm-crossplane-key-")
            for data in doc.get("spec", {}).get("data", [])
        )
    ]
    assert published_key_secrets
    published_connections = [
        data["remoteRef"]["key"]
        for doc in published_key_secrets
        for data in doc["spec"]["data"]
        if data["remoteRef"]["key"].startswith("litellm-crossplane-key-")
    ]
    assert len(published_connections) == len(set(published_connections))
    assert set(published_connections) == {
        key["spec"]["writeConnectionSecretToRef"]["name"]
        for key in keys.values()
        if "writeConnectionSecretToRef" in key["spec"]
    }
    assert all(
        data["remoteRef"]["property"] == "attribute.key"
        for doc in published_key_secrets
        for data in doc["spec"]["data"]
        if data["remoteRef"]["key"].startswith("litellm-crossplane-key-")
    )


def test_namespace_readers_can_reconcile_before_the_application(manifests_by_path: ManifestsByPath) -> None:
    # Diagnostics must come up even when the application in the target namespace is unhealthy.
    graph = manifests_by_path[Path(HAND_WRITTEN_ROOT, "flux/kustomizations.k8s.yaml")]
    roles = find_resource(graph, "Kustomization", "claude-rbac")["metadata"]
    root = Path(GENERATED_ROOT, "agents/namespace-rbac")
    readers = [
        doc["spec"]
        for doc in graph
        if doc["kind"] == "Kustomization" and Path(doc["spec"].get("path", "")).parent == root
    ]
    assert {Path(spec["path"]) for spec in readers} == {root / namespace for namespace in NAMESPACE_DIAGNOSTICS}
    for spec in readers:
        assert spec["dependsOn"] == [{"name": roles["name"], "namespace": roles["namespace"]}], spec["path"]


def test_goldilocks_explicit_decision(active_manifests_by_path: ManifestsByPath) -> None:
    update_mode = "goldilocks.fairwinds.com/vpa-update-mode"
    enabled = "goldilocks.fairwinds.com/enabled"
    missing = sorted(
        f"{path}: Namespace '{doc['metadata']['name']}'"
        for path, docs in active_manifests_by_path.items()
        for doc in docs
        if doc.get("kind") == "Namespace"
        and update_mode not in (labels := (doc["metadata"].get("labels") or {}))
        and labels.get(enabled) != "false"
    )
    assert not missing, "Generated Namespaces must label their Goldilocks decision:\n" + "\n".join(missing)


if __name__ == "__main__":
    pytest_bazel.main()
