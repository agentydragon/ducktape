"""Bazel recipe for the isolated MCP recovery scenarios."""

load("//agentplane/system_tests/k3s:defs.bzl", "K3S_BINARY", "K3S_BINARY_RLOCATION", "K3S_EXEC_PROPERTIES", "K3S_PERSISTENCE_PROPERTIES", "K3S_TAGS", "PKI_INSTALL_DATA", "PKI_INSTALL_ENV", "k3s_recycling_key")
load("//devinfra/python:defs.bzl", "py_test")

def mcp_recovery_test(name, fixture_manifest, image_manifest):
    """Declare one K3s test action for a disruptive recovery scenario.

    Args:
        name: Test target and Python source basename.
        fixture_manifest: Rendered Kubernetes fixture label.
        image_manifest: Label for the image list that fixture needs.
    """
    py_test(
        name = name,
        size = "enormous",
        srcs = [name + ".py"],
        data = PKI_INSTALL_DATA + [
            K3S_BINARY,
            image_manifest,
            fixture_manifest,
        ],
        env = PKI_INSTALL_ENV | {
            "K3S_BINARY_RLOCATION": K3S_BINARY_RLOCATION,
            "K3S_FIXTURE_RLOCATION": "$(rlocationpath {})".format(fixture_manifest),
            "K3S_IMAGE_MANIFEST_RLOCATION": "$(rlocationpath {})".format(image_manifest),
        },
        exec_properties = K3S_EXEC_PROPERTIES | K3S_PERSISTENCE_PROPERTIES | {
            "test.runner-recycling-key": k3s_recycling_key(vm = False),
        },
        tags = K3S_TAGS,
        deps = [
            ":conftest",
            "//:conftest",
            "//agentplane/system_tests:conftest",
            "//agentplane/system_tests/deployment:pytest_plugin",
            "//agentplane/system_tests/driver:cluster",
            "//agentplane/system_tests/driver:executor",
            "//agentplane/system_tests/driver:sandbox",
            "//agentplane/system_tests/driver:scripted_upstream",
            "//agentplane/system_tests/scenarios:gateway_recovery",
            "//agentplane/system_tests/scenarios:central_sampler",
            "@pypi//pytest",
            "@pypi//pytest_bazel",
        ],
    )
