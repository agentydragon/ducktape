"""Integration tests that run the Environment Runtime with Docker."""

load("//devinfra/python:defs.bzl", "py_test")

def runtime_integration_test(env = {}, exec_properties = {}, **kwargs):
    """Run with the Runtime Pod's unprivileged identity and VM-local Docker."""
    py_test(
        # The Pod user cannot open the root-only Docker socket.
        env = {"DOCKER_HOST": "tcp://127.0.0.1:2375"} | env,
        exec_properties = {
            "test.dockerUser": "1000:1000",
            "test.nonroot-workspace": "true",
            "test.enable-dockerd-tcp": "true",
        } | exec_properties,
        requires_docker = True,
        **kwargs
    )
