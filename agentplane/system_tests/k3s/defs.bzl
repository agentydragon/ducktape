"""Shared image inputs and execution properties for k3s system tests."""

load("@artifact_pins//:pins.bzl", "CERT_MANAGER_V1_21_3_RELEASE_SHA256", "HELM_3_20_2_LINUX_AMD64_SHA256", "K3S_LINUX_AMD64_SHA256", "KUBEVIRT_OPERATOR_BUNDLE_SHA256", "KYVERNO_INSTALL_SHA256", "TRUST_MANAGER_CHART_V0_25_0_SHA256")
load("@aspect_bazel_lib//lib:paths.bzl", "to_rlocation_path")
load("@image_pins//:pins.bzl", "CERT_MANAGER_CAINJECTOR_DIGEST", "CERT_MANAGER_CAINJECTOR_REFERENCE", "CERT_MANAGER_CONTROLLER_DIGEST", "CERT_MANAGER_CONTROLLER_REFERENCE", "CERT_MANAGER_WEBHOOK_DIGEST", "CERT_MANAGER_WEBHOOK_REFERENCE", "GENERIC_DEVICE_PLUGIN_REFERENCE", "KUBEVIRT_VIRT_API_DIGEST", "KUBEVIRT_VIRT_API_REFERENCE", "KUBEVIRT_VIRT_CONTROLLER_DIGEST", "KUBEVIRT_VIRT_CONTROLLER_REFERENCE", "KUBEVIRT_VIRT_HANDLER_DIGEST", "KUBEVIRT_VIRT_HANDLER_REFERENCE", "KUBEVIRT_VIRT_LAUNCHER_DIGEST", "KUBEVIRT_VIRT_LAUNCHER_REFERENCE", "KUBEVIRT_VIRT_OPERATOR_DIGEST", "KUBEVIRT_VIRT_OPERATOR_REFERENCE", "KYVERNO_KYVERNOPRE_DIGEST", "KYVERNO_KYVERNOPRE_REFERENCE", "KYVERNO_KYVERNO_DIGEST", "KYVERNO_KYVERNO_REFERENCE", "TRUST_MANAGER_DIGEST", "TRUST_MANAGER_REFERENCE")

K3S_EXEC_PROPERTIES = {
    "dockerNetwork": "bridge",
    "EstimatedComputeUnits": "4",
    "EstimatedFreeDiskBytes": "50GB",
}

# BuildBuddy injects the lifecycle permission only when executing the remote action. Putting it
# in py_test.env would also enable persistence under local Bazel execution.
K3S_PERSISTENCE_PROPERTIES = {
    "test.env-overrides": "AGENTPLANE_K3S_EXECUTOR_PERSISTENCE=1",
    # Local-only trial after the December 2026 XCR restore failures. See debug/retained_baseline/firecracker_xcr.md
    # and https://github.com/agentydragon/ducktape/actions/runs/48953790843/attempts/1
    # Keep local K3s reuse but exclude cross-host restores while we test the CPU compatibility hypothesis.
    # Revisit after comparing restore failures, cold starts and setup latency against remote reuse.
    "test.allow-remote-snapshots": "false",
}

# Where a KVM test runs. Its size is not defaulted here: each KVM suite declares test.EstimatedCPU,
# test.EstimatedMemory and test.EstimatedFreeDiskBytes in its own exec_properties, beside the test it describes.
KVM_EXEC_PROPERTIES = {
    "test.Pool": "kvm-vm",
    "test.init-dockerd": "false",
    "test.recycle-runner": "false",
    "test.use-self-hosted-executors": "true",
    "test.workload-isolation-type": "docker",
}

# Application, runner and guest images stay per-action inputs. Only pinned retained
# infrastructure selects the snapshot family; the runtime fingerprint still verifies helpers,
# CRDs, rendered releases, configuration and actual image layouts before attaching.
_COMMON_BASELINE_DIGESTS = [
    K3S_LINUX_AMD64_SHA256,
    CERT_MANAGER_V1_21_3_RELEASE_SHA256,
    TRUST_MANAGER_CHART_V0_25_0_SHA256,
    HELM_3_20_2_LINUX_AMD64_SHA256,
    CERT_MANAGER_CONTROLLER_DIGEST,
    CERT_MANAGER_WEBHOOK_DIGEST,
    CERT_MANAGER_CAINJECTOR_DIGEST,
    TRUST_MANAGER_DIGEST,
]

_VM_BASELINE_DIGESTS = [
    KUBEVIRT_OPERATOR_BUNDLE_SHA256,
    KYVERNO_INSTALL_SHA256,
    KUBEVIRT_VIRT_OPERATOR_DIGEST,
    KUBEVIRT_VIRT_API_DIGEST,
    KUBEVIRT_VIRT_CONTROLLER_DIGEST,
    KUBEVIRT_VIRT_HANDLER_DIGEST,
    KUBEVIRT_VIRT_LAUNCHER_DIGEST,
    KYVERNO_KYVERNO_DIGEST,
    KYVERNO_KYVERNOPRE_DIGEST,
]

def k3s_recycling_key(vm):
    """Select the tmpfs or disk baseline from its authoritative infrastructure pin digests."""
    return "k3s-persistence-v7-" + "-".join(
        _COMMON_BASELINE_DIGESTS + (_VM_BASELINE_DIGESTS if vm else []),
    )

POD_EXEC_PROPERTIES = K3S_EXEC_PROPERTIES | K3S_PERSISTENCE_PROPERTIES | {
    "test.runner-recycling-key": k3s_recycling_key(vm = False),
}

VM_DIAGNOSTICS_OFF = {
    "AGENTPLANE_VM_BOOT_EVIDENCE": "0",
    "AGENTPLANE_VM_SHUTDOWN_DIAGNOSTIC": "0",
    "K3S_PROFILE_GUEST_ROOT": "0",
}

# A test that runs a k3s stack in its action. Such a test is an ordinary target otherwise: PR CI
# runs it when its inputs change, and a pass caches.
K3S_TAGS = ["requires-network"]

K3S_TOOL = {"K3S_BINARY_RLOCATION": "@k3s_linux_amd64//file:k3s"}

_PKI_INSTALL_MANIFESTS = {
    "CERT_MANAGER_INSTALL_RLOCATION": "@cert_manager_v1_21_3_release//file",
    "TRUST_MANAGER_INSTALL_RLOCATION": "//agentplane/system_tests/k3s/pki:trust_manager_install_yaml",
}
KUBEVIRT_INSTALL = {
    "KUBEVIRT_OPERATOR_RLOCATION": "@kubevirt_operator_bundle//file",
    "KYVERNO_INSTALL_RLOCATION": "@kyverno_install//file",
}

def fixture_runfiles(labels):
    """Declare each fixture input once by its runfiles environment variable."""
    return struct(
        data = labels.values(),
        env = {key: "$(rlocationpath {})".format(label) for key, label in labels.items()},
    )

RELEASE_MANIFESTS = fixture_runfiles(_PKI_INSTALL_MANIFESTS | KUBEVIRT_INSTALL)

def k3s_fixture(*, manifests, images, kubevirt = False):
    """Pair the rendered fixture with its image inventory for py_test.data and py_test.env."""
    labels = _PKI_INSTALL_MANIFESTS | K3S_TOOL | {
        "K3S_IMAGE_MANIFEST_RLOCATION": images,
        "K3S_FIXTURE_RLOCATION": manifests,
    }
    if kubevirt:
        labels |= KUBEVIRT_INSTALL
    return fixture_runfiles(labels)

# Each entry is an OCI image target mapped to the reference used when importing it into k3s.
# Keep shared image facts here; each BUILD target selects the image groups it needs.
# Fixture and guest references stay under baseline.FIXTURE_IMAGE_REPOSITORIES: a stack removes
# such images that its manifest does not declare.
BACKEND_SERVICE_IMAGES = {
    "@nginx_unprivileged_linux_amd64": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-docs-base:unset",
    "//agentplane/action_service:service_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-action-service:unset",
    "//agentplane/egress/cmd:image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-egress-proxy:unset",
    "//agentplane/egress:sidecar_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-egress-sidecar:unset",
    "//agentplane/history_service:service_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-history-service:unset",
    "//agentplane/llm_ingress:image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-llm-ingress:unset",
    "//agentplane/notification_service:service_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-notification-service:unset",
    "//agentplane/policy_controller:image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-policy-controller:unset",
    "//agentplane/session_dispatcher:image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-sessions:unset",
    "//agentplane/environments:runtime_gateway_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-runtime-gateway:unset",
    "//agentplane/environments:image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-environments:unset",
    "@postgres_18_minimal_linux_amd64": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-postgres:unset",
}
APP_IMAGES = {
    "//agentplane/app:image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-app:unset",
}
ENVIRONMENT_TOOLS_REFERENCE = "registry-gitlab.allegedly.works/agentydragon/ducktape/environment-tools:unset"
HARNESSES_IMAGES = {
    "//agentplane/system_tests/deployment:environment_tools_harnesses_image": ENVIRONMENT_TOOLS_REFERENCE,
}
CENTRAL_IMAGES = {
    "//agentplane/sampler/cmd:service_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-central-sampler:unset",
}
MCP_FIXTURE_IMAGES = {
    "@dex_linux_amd64": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-dex:unset",
    "@mcp_everything_linux_amd64": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-mcp-everything:unset",
    "//agentplane/action_service/testing:oauth_mcp_server_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-oauth-fixture:unset",
}
PKI_IMAGES = {
    "@cert_manager_controller_linux_amd64": CERT_MANAGER_CONTROLLER_REFERENCE,
    "@cert_manager_webhook_linux_amd64": CERT_MANAGER_WEBHOOK_REFERENCE,
    "@cert_manager_cainjector_linux_amd64": CERT_MANAGER_CAINJECTOR_REFERENCE,
    "@trust_manager_linux_amd64": TRUST_MANAGER_REFERENCE,
}
VM_IMAGES = {
    "@kubevirt_virt_api_linux_amd64": KUBEVIRT_VIRT_API_REFERENCE,
    "@kubevirt_virt_controller_linux_amd64": KUBEVIRT_VIRT_CONTROLLER_REFERENCE,
    "@kubevirt_virt_handler_linux_amd64": KUBEVIRT_VIRT_HANDLER_REFERENCE,
    "@kubevirt_virt_launcher_linux_amd64": KUBEVIRT_VIRT_LAUNCHER_REFERENCE,
    "@kubevirt_virt_operator_linux_amd64": KUBEVIRT_VIRT_OPERATOR_REFERENCE,
    "@kyverno_kyverno_linux_amd64": KYVERNO_KYVERNO_REFERENCE,
    "@kyverno_kyvernopre_linux_amd64": KYVERNO_KYVERNOPRE_REFERENCE,
}
VM_GUEST_BOOT_IMAGE = {
    "//agentplane/system_tests/vm/guest:boot_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-vm-guest-boot:unset",
}
VM_GUEST_ROOT_IMAGE = {
    "//agentplane/system_tests/vm/guest:root_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-vm-guest-root:unset",
}
VM_GUEST_ROOT_PROFILE_IMAGE = {
    "//agentplane/system_tests/vm/guest:root_profile_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-vm-guest-root-profile:unset",
}
RUNNER_DISK_IMAGE = {
    "//agentplane/env/images:disk_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-runner-disk:unset",
}
DELETION_TEST_DISK_IMAGE = {
    "//agentplane/system_tests/deployment:deletion_test_disk_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-runner-disk:unset",
}
VM_RUNNER_DISK_IMAGE = {
    "//agentplane/system_tests/vm:test_runner_disk_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-runner-disk:unset",
}

FIRECRACKER_GUEST_IMAGES = {
    "//agentplane/firecracker:image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-firecracker-launcher:unset",
    "//agentplane/system_tests/firecracker:boot_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-environment-firecracker:unset",
}

MCP_EDGE_IMAGES = {
    "//agentplane/mcp_edge:service_image": "registry-gitlab.allegedly.works/agentydragon/ducktape/agentplane-mcp-edge:unset",
}
GENERIC_DEVICE_PLUGIN_IMAGE = {
    "@generic_device_plugin_linux_amd64": GENERIC_DEVICE_PLUGIN_REFERENCE,
}

_IMAGE_GROUPS = ["fixture", "pki", "vm", "guest"]

def _image_manifest_impl(ctx):
    groups = {}
    runfiles = ctx.runfiles()
    for name in _IMAGE_GROUPS:
        references = {}
        for image, reference in getattr(ctx.attr, name).items():
            files = image[DefaultInfo].files.to_list()
            if len(files) != 1:
                fail("expected one OCI layout from %s, got %s" % (image.label, files))
            if reference in references:
                fail("duplicate image reference in %s: %s" % (name, reference))
            references[reference] = to_rlocation_path(ctx, files[0])
            runfiles = runfiles.merge(ctx.runfiles(transitive_files = image[DefaultInfo].files))
            runfiles = runfiles.merge(image[DefaultInfo].default_runfiles)
        groups[name] = references
    out = ctx.actions.declare_file(ctx.label.name + ".json")
    ctx.actions.write(out, json.encode(groups))
    return [DefaultInfo(files = depset([out]), runfiles = runfiles.merge(ctx.runfiles([out])))]

image_manifest = rule(
    implementation = _image_manifest_impl,
    attrs = {name: attr.label_keyed_string_dict(allow_files = True) for name in _IMAGE_GROUPS},
    doc = "Write grouped image references and OCI layout runfiles paths to one JSON manifest.",
)

def k3s_tcg_vm_image_manifest(name):
    """Declare only the KubeVirt and CI guest image layouts for a standalone TCG VMI test."""
    image_manifest(
        name = name,
        testonly = True,
        fixture = {},
        pki = {},
        vm = VM_IMAGES,
        guest = VM_GUEST_BOOT_IMAGE | VM_GUEST_ROOT_IMAGE | VM_RUNNER_DISK_IMAGE,
    )

def k3s_pki_image_manifest(name):
    """Declare the retained PKI controllers without application or guest images."""
    image_manifest(name = name, testonly = True, pki = PKI_IMAGES)
