"""Loading suite fixtures must not provision a deployment until a test requests one."""

import pytest
import pytest_bazel

pytest_plugins = ("pytester",)

# The nested test loads the deployment plugin by module name.
# gazelle:include_dep //agentplane/system_tests/deployment:pytest_plugin
# gazelle:include_dep //agentplane/system_tests/deployment:scripted_pytest_plugin


@pytest.mark.parametrize(
    "plugins",
    [
        ("agentplane.system_tests.deployment.pytest_plugin",),
        (
            "agentplane.system_tests.deployment.pytest_plugin",
            "agentplane.system_tests.deployment.scripted_pytest_plugin",
        ),
    ],
)
def test_plugin_does_not_start_a_stack_for_unrelated_tests(pytester: pytest.Pytester, plugins: tuple[str, ...]) -> None:
    pytester.makepyfile(
        f"""
        pytest_plugins = {plugins!r}

        def test_helper():
            pass
        """
    )
    # No K3S_* artifact environment is supplied. An autouse deployment would try to read it.
    result = pytester.runpytest("--import-mode=importlib")
    result.assert_outcomes(passed=1)


if __name__ == "__main__":
    pytest_bazel.main()
