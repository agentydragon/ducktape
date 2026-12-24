"""History Service Action presentation examples."""

import pytest
import pytest_bazel

from agentplane.app.frontend.actions.testing.action_presentation_cases import (
    EXAMPLE_SESSION,
    ActionExample,
    ActionPresentationCases,
)

pytestmark = pytest.mark.asyncio(loop_scope="session")


class TestActionPresentations(ActionPresentationCases):
    examples = (
        ActionExample(
            "history",
            "read_session_events",
            {"session_id": EXAMPLE_SESSION, "after_cursor": "12", "limit": 50},
            {"entries": [], "last_cursor": "12"},
            "Returned 0 events",
            compact_card_expands=False,
        ),
        ActionExample(
            "history",
            "list_session_turns",
            {"session_id": EXAMPLE_SESSION, "limit": 20, "before_turn_id": "turn-9"},
            {
                "turns": [
                    {
                        "turn_id": "turn-8",
                        "first_cursor": "40",
                        "completed_cursor": "47",
                        "status": "TURN_STATUS_COMPLETED",
                    },
                    {"turn_id": "turn-7", "first_cursor": "31"},
                ],
                "through_cursor": "52",
            },
            "Completed · turn turn-8",
            compact_card_expands=False,
        ),
        ActionExample(
            "history",
            "wait_for_turn",
            {"session_id": EXAMPLE_SESSION, "after_cursor": "12", "wait_seconds": 15},
            {
                "completed": True,
                "turn": {"turn_id": "turn-5", "status": "TURN_STATUS_SUCCEEDED"},
                "resume_after_cursor": "47",
            },
            "Succeeded · turn turn-5",
            compact_card_expands=False,
        ),
        ActionExample(
            "history",
            "get_session_summary",
            {"session_id": EXAMPLE_SESSION},
            {"session_id": EXAMPLE_SESSION, "committed_cursor": "47", "last_turn_status": "TURN_STATUS_SUCCEEDED"},
            "Last turn Succeeded",
            compact_card_expands=False,
        ),
        ActionExample(
            "history",
            "read_turns",
            {"session_id": EXAMPLE_SESSION, "count": 5, "page_cursor": "recorded-next-page"},
            {
                "session_id": EXAMPLE_SESSION,
                "source": "history",
                "gaps": [{"first": "3", "last": "4"}],
                "turns": [
                    {
                        "turn_id": "turn-5",
                        "input": [{"text": "Review the deployment notes."}],
                        "tool_calls": [{"name": "get_file_contents"}],
                        "status": "TURN_STATUS_SUCCEEDED",
                        "final_assistant_message": "The readiness checks are documented.",
                    }
                ],
            },
            "Some history is missing.",
            compact_card_expands=False,
        ),
    )


if __name__ == "__main__":
    pytest_bazel.main()
