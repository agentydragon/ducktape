import pytest
import pytest_bazel

from agentplane.session_instructions.platform_instructions import SessionRuntime, render_platform_instructions


@pytest.mark.parametrize("runtime", list(SessionRuntime))
def test_platform_instructions_render_for_each_runtime(runtime: SessionRuntime) -> None:
    assert render_platform_instructions(session_runtime=runtime)


if __name__ == "__main__":
    pytest_bazel.main()
