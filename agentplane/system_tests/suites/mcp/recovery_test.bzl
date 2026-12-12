"""Bazel recipe for the isolated MCP recovery scenarios."""

load("//agentplane/system_tests/k3s:defs.bzl", "K3S_EXEC_PROPERTIES", "K3S_PERSISTENCE_PROPERTIES", "K3S_TAGS", "k3s_fixture", "k3s_recycling_key")
load("//devinfra/python:defs.bzl", "py_test")

def mcp_recovery_test(name, fixture_manifest, image_manifest):
    """Declare one K3s test action for a disruptive recovery scenario.

    Args:
        name: Test target and Python source basename.
        fixture_manifest: Rendered Kubernetes fixture label.
        image_manifest: Label for the image list that fixture needs.
    """
    fixture = k3s_fixture(manifests = fixture_manifest, images = image_manifest)
    py_test(
        name = name,
        size = "enormous",
        srcs = [name + ".py"],
        data = fixture.data,
        env = fixture.env,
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
