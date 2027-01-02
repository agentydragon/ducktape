import pytest
import pytest_bazel

from agentplane.session_instructions.platform_instructions import SessionRuntime, render_platform_instructions


@pytest.mark.parametrize("runtime", list(SessionRuntime))
def test_platform_guide_describes_the_selected_runtime(runtime: SessionRuntime) -> None:
    guide = render_platform_instructions(
        egress_api_url="http://test-egress.invalid",
        actions_service_url="http://test-actions.invalid",
        sessions_service_url="http://test-sessions.invalid",
        docs_service_url="http://docs:8080",
        environments_service_url="http://test-environments.invalid",
        session_runtime=runtime,
    )

    guide = " ".join(guide.split())
    # Keep the guide compact, including the full enum names in its worker command.
    assert len(guide) < 3_610
    assert (
        "agentplane notifications subscribe session WORKER_SESSION_ID --event SESSION_EVENT_NAME_TURN_ENDED "
        "--event SESSION_EVENT_NAME_CLOSED --event SESSION_EVENT_NAME_FAILED"
    ) in guide
    assert "Environment Runtime" in guide
    assert "http://test-actions.invalid" in guide
    assert "http://test-sessions.invalid" in guide
    assert "http://docs:8080" in guide
    assert "http://test-environments.invalid" in guide
    assert "http://test-egress.invalid" in guide
    assert "/notifications/inbox_handling.md" in guide
    assert "CLI API responses are ProtoJSON." in guide
    assert "agentplane egress rules" in guide
    assert "/actions/session_delegation.md" in guide
    assert "GitHub Observer HTTP listener is reserved for the signed GitHub webhook" in guide
    assert "agentplane guide PATH" in guide
    assert "/platform.md" in guide
    match runtime:
        case SessionRuntime.NATIVE_HARNESS:
            assert "You run inside an Agentplane Environment" in guide
            assert "runs your native harness" in guide
            assert "outside the Environment" not in guide
        case SessionRuntime.CENTRAL_SAMPLER:
            assert "outside the Environment" in guide
            assert "You run inside an Agentplane Environment" not in guide
            assert "provider conversation and Code Mode host run in the central sampler" in guide


if __name__ == "__main__":
    pytest_bazel.main()
