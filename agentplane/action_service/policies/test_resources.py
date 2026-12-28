"""Strict validation of typed auto-approval grants."""

from __future__ import annotations

import pytest
import pytest_bazel
from pydantic import JsonValue

from agentplane.action_service.policies.exact_actions import ExactActions
from agentplane.action_service.policies.registry import CallerIdentity
from agentplane.action_service.policies.resources import parse_action_grant


@pytest.mark.parametrize(
    ("approval", "reason"),
    [
        ({"allowAll": {}}, "unknown evaluator"),
        ({"callerIdentity": {}, "actions": {"github": ["x"]}}, "actions"),
        ({"callerIdentity": {}, "executionProfileId": "caller"}, "executionProfileId"),
        ({"exactActions": {}}, "actions"),
        ({"exactActions": {}, "actions": {"github": []}}, "actions"),
        ({"exactActions": {"extra": 1}, "actions": {"github": ["x"]}}, "extra"),
        ({"exactActions": {"actions": {"github": ["x"]}}}, "unexpected evaluator fields"),
        ({"argumentSchema": {"type": "nope"}, "actions": {"github": ["x"]}}, "not a valid JSON Schema"),
        ({"actions": {"github": ["x"]}}, "one evaluator"),
        ({"githubRepository": {"owner": "o"}, "actions": {"github": ["x"]}}, "repository"),
        ({"githubPublicRepository": {"owner": "o"}, "actions": {"github": ["x"]}}, "owner"),
        ({"homeAssistantEntityControl": {}, "actions": {"ha-test": ["ha_call_service"]}}, "entities"),
        ({"exactActions": {}, "actions": {"github": ["Not-A-Key"]}}, "actions"),
        ({"exactActions": {}, "argumentSchema": {}, "actions": {"github": ["x"]}}, "one evaluator"),
    ],
)
def test_invalid_approval(approval: dict[str, JsonValue], reason: str) -> None:
    with pytest.raises(ValueError, match=reason):
        parse_action_grant({"autoApprove": approval})


def test_auto_approval_must_be_the_only_permission() -> None:
    assert parse_action_grant({"readStoragePoolInventory": {}}) is None
    assert isinstance(parse_action_grant({"autoApprove": {"callerIdentity": {}}}), CallerIdentity)
    with pytest.raises(ValueError, match="single autoApprove"):
        parse_action_grant({"autoApprove": {"callerIdentity": {}}, "readStoragePoolInventory": {}})


@pytest.mark.parametrize("selector", [None, "caller"])
def test_execution_profile_selector(selector: str | None) -> None:
    approval: dict[str, JsonValue] = {"exactActions": {}, "actions": {"sessions": ["change_model"]}}
    parsed = parse_action_grant({"autoApprove": {**approval, "executionProfileId": selector}})
    assert isinstance(parsed, ExactActions)
    assert parsed.execution_profile_id == selector
    if selector is None:
        assert parsed == parse_action_grant({"autoApprove": approval})


if __name__ == "__main__":
    pytest_bazel.main()
