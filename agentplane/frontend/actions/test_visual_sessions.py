"""sessions Action presentation examples."""

import pytest
import pytest_bazel

from agentplane.frontend.actions.testing.action_presentation_cases import (
    EXAMPLE_COMMAND,
    EXAMPLE_ENVIRONMENT,
    EXAMPLE_SESSION,
    ActionExample,
    ActionPresentationCases,
)

pytestmark = pytest.mark.asyncio(loop_scope="session")


class TestActionPresentations(ActionPresentationCases):
    examples = (
        ActionExample(
            "sessions",
            "create",
            {
                "identity": {"uid": "example-identity"},
                "session_id": EXAMPLE_SESSION,
                "spec": {
                    "placement": {
                        "environment_hosted": {
                            "environment_uid": EXAMPLE_ENVIRONMENT["uid"],
                            "harness": "HARNESS_CODEX",
                        }
                    },
                    "model": "gpt-5.4",
                    "cwd": "/workspace",
                    "instructions": "Use the project changelog for context.",
                },
                "setup_script": "git status --short",
            },
            {"session": {"session_id": EXAMPLE_SESSION, "status": {"materialization": "MATERIALIZATION_WAITING"}}},
            "Session created · Waiting",
        ),
        ActionExample(
            "sessions",
            "get_session",
            {"session_id": EXAMPLE_SESSION},
            {"session": {"session_id": EXAMPLE_SESSION, "status": {"materialization": "MATERIALIZATION_READY"}}},
            "Dispatcher Session record · Ready",
            compact_card_expands=False,
        ),
        ActionExample(
            "sessions",
            "list_sessions",
            {"limit": 20},
            {"sessions": [{"session_id": EXAMPLE_SESSION}], "next_page_token": "next-page"},
            "More Sessions available.",
            compact_card_expands=False,
        ),
        ActionExample(
            "sessions",
            "get_dispatch",
            {"command_id": EXAMPLE_COMMAND},
            {
                "dispatch": {
                    "command_id": EXAMPLE_COMMAND,
                    "session_id": EXAMPLE_SESSION,
                    "state": "DELIVERY_STATE_DELIVERING_TO_RUNNER",
                }
            },
            "Delivering to the runner",
            compact_card_expands=False,
        ),
        ActionExample(
            "sessions",
            "submit_input",
            {
                "target": EXAMPLE_ENVIRONMENT,
                "session_id": EXAMPLE_SESSION,
                "command_id": EXAMPLE_COMMAND,
                "text": "Review the deployment notes.",
            },
            {"dispatch": {"session_id": EXAMPLE_SESSION, "state": "DELIVERY_STATE_QUEUED_IN_DISPATCHER"}},
            "Queued for delivery",
        ),
        ActionExample(
            "sessions",
            "cancel_input",
            {"session_id": EXAMPLE_SESSION, "command_id": EXAMPLE_COMMAND},
            {"dispatch": {"session_id": EXAMPLE_SESSION, "state": "DELIVERY_STATE_CANCELLED_IN_DISPATCHER"}},
            "Cancelled before delivery",
        ),
        ActionExample(
            "sessions",
            "interrupt_turn",
            {
                "target": EXAMPLE_ENVIRONMENT,
                "session_id": EXAMPLE_SESSION,
                "command_id": EXAMPLE_COMMAND,
                "turn_id": "turn-5",
            },
            {"dispatch": {"session_id": EXAMPLE_SESSION, "state": "DELIVERY_STATE_RUNNER_ADMITTED"}},
            "Recorded by the runner",
        ),
        ActionExample(
            "sessions",
            "change_model",
            {
                "target": EXAMPLE_ENVIRONMENT,
                "session_id": EXAMPLE_SESSION,
                "command_id": EXAMPLE_COMMAND,
                "model": "gpt-5.4",
            },
            {"dispatch": {"session_id": EXAMPLE_SESSION, "state": "DELIVERY_STATE_QUEUED_IN_DISPATCHER"}},
            "Queued for delivery",
        ),
        ActionExample(
            "sessions",
            "change_reasoning_effort",
            {
                "target": EXAMPLE_ENVIRONMENT,
                "session_id": EXAMPLE_SESSION,
                "command_id": EXAMPLE_COMMAND,
                "effort": "high",
            },
            {"dispatch": {"session_id": EXAMPLE_SESSION, "state": "DELIVERY_STATE_QUEUED_IN_DISPATCHER"}},
            "Queued for delivery",
        ),
    )


if __name__ == "__main__":
    pytest_bazel.main()
