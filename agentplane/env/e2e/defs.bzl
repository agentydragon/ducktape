"""Python integration tests that run the Environment Runtime with Docker."""

load("//agentplane/env/e2e/testing:exec_properties.bzl", "NATIVE_RUNNER_DOCKER_ENV", "NATIVE_RUNNER_DOCKER_EXEC_PROPERTIES")
load("//devinfra/python:defs.bzl", "py_test")

def runtime_integration_test(**kwargs):
    """Run with the Runtime Pod's unprivileged identity and VM-local Docker."""

    kwargs["env"] = NATIVE_RUNNER_DOCKER_ENV | kwargs.get("env", {})

    py_test(
        env = kwargs.pop("env"),
        exec_properties = NATIVE_RUNNER_DOCKER_EXEC_PROPERTIES,
        requires_docker = True,
        **kwargs
    )
