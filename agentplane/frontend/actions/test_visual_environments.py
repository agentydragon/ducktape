"""environments Action presentation examples."""

import pytest
import pytest_bazel

from agentplane.frontend.actions.testing.action_presentation_cases import (
    EXAMPLE_ENVIRONMENT,
    ActionExample,
    ActionPresentationCases,
)

pytestmark = pytest.mark.asyncio(loop_scope="session")

ENVIRONMENT_VIEW = {
    **EXAMPLE_ENVIRONMENT,
    "configuration": {"spec": {"kubernetes_pod": {}}},
    "observed_state": {"operating_mode": "OPERATING_MODE_RUNNING", "readiness": {"state": "READINESS_STATE_READY"}},
}


class TestActionPresentations(ActionPresentationCases):
    examples = (
        ActionExample(
            "environments",
            "ListEnvironments",
            {"limit": 12},
            {"items": [ENVIRONMENT_VIEW]},
            "Pod",
            compact_card_expands=False,
        ),
        ActionExample(
            "environments",
            "GetEnvironment",
            {"environment_uid": EXAMPLE_ENVIRONMENT["uid"]},
            {"environment": ENVIRONMENT_VIEW},
            "Pod",
            compact_card_expands=False,
        ),
        ActionExample(
            "environments",
            "ResumeEnvironment",
            {"environment_uid": EXAMPLE_ENVIRONMENT["uid"], "resume_token": "recorded-token"},
            {"environment_uid": EXAMPLE_ENVIRONMENT["uid"], "outcome": "RESUME_OUTCOME_REQUESTED"},
            "Resume requested",
        ),
    )


if __name__ == "__main__":
    pytest_bazel.main()
