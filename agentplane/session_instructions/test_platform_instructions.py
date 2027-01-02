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
    assert len(guide) < 3_610
    assert "/notifications/inbox_handling.md" in guide
    assert "/actions/session_delegation.md" in guide
    assert "/platform.md" in guide
    match runtime:
        case SessionRuntime.NATIVE_HARNESS:
            assert "You run inside an Agentplane Environment" in guide
            assert "runs your native harness" in guide
            for endpoint in ("actions", "sessions", "environments", "egress"):
                assert f"http://test-{endpoint}.invalid" in guide
            assert "http://docs:8080" in guide
            assert "agentplane guide PATH" in guide
            assert "agentplane egress rules" in guide
            assert "GitHub Observer HTTP listener is reserved for the signed GitHub webhook" in guide
            assert (
                "agentplane notifications subscribe session WORKER_SESSION_ID --event SESSION_EVENT_NAME_TURN_ENDED "
                "--event SESSION_EVENT_NAME_CLOSED --event SESSION_EVENT_NAME_FAILED"
            ) in guide
        case SessionRuntime.CENTRAL_SAMPLER:
            assert "outside any Environment" in guide
            assert "omit the execution profile" in guide
            assert "agentplane notifications" not in guide
            assert "agentplane rpc" not in guide
            for rpc in (
                "CreateSubscription",
                "GetSubscription",
                "ListSubscriptions",
                "RenewSubscription",
                "CancelSubscription",
                "AppendMailboxMessage",
                "ReadMailbox",
                "AcknowledgeMailbox",
            ):
                assert f"sessions__{rpc}" in guide


if __name__ == "__main__":
    pytest_bazel.main()
