"""Strict validation of action_auto_approve PolicySet rules."""

from __future__ import annotations

from typing import Any

import pytest
import pytest_bazel
from pydantic import JsonValue, ValidationError

from agentplane.action_service.policies.exact_actions import ExactActions
from agentplane.action_service.policies.resources import parse_action_grant, parse_action_rule


def rule(policy: dict[str, Any]) -> dict[str, Any]:
    return {"type": "action_auto_approve", "policy": policy}


@pytest.mark.parametrize(
    ("policy", "located"),
    [
        ({"type": "allow_all", "actions": {"github": ["x"]}}, "policy"),
        ({"type": "caller_identity", "actions": {"github": ["x"]}}, "actions"),
        ({"type": "caller_identity", "executionProfileId": "caller"}, "executionProfileId"),
        ({"type": "exact_actions"}, "actions"),
        ({"type": "exact_actions", "actions": {"github": []}}, "actions"),
        ({"type": "exact_actions", "actions": {"github": ["x"]}, "extra": 1}, "extra"),
        (
            {"type": "argument_schema", "actions": {"github": ["x"]}, "schema": {"type": "nope"}},
            "not a valid JSON Schema",
        ),
        ({"type": "argument_schema", "actions": {"github": ["x"]}}, "schema"),
        ({"type": "github_repository", "actions": {"github": ["x"]}, "owner": "o"}, "repository"),
        ({"type": "github_public_repository", "actions": {"github": ["x"]}, "owner": "o"}, "owner"),
        ({"type": "home_assistant_entity_control", "actions": {"ha-test": ["ha_call_service"]}}, "entities"),
        ({"type": "exact_actions", "actions": {"github": ["Not-A-Key"]}}, "actions"),
    ],
)
def test_an_invalid_action_rule_is_rejected(policy: dict[str, Any], located: str) -> None:
    with pytest.raises((ValidationError, ValueError)) as error:
        parse_action_rule(rule(policy))
    assert located in str(error.value)


def test_a_rule_with_an_unknown_key_is_not_accepted() -> None:
    with pytest.raises(ValidationError, match="extra"):
        parse_action_rule({**rule({"type": "exact_actions", "actions": {"github": ["x"]}}), "extra": 1})


def test_another_readers_rule_is_skipped_and_an_auto_approve_rule_yields_its_policy() -> None:
    assert parse_action_rule({"type": "kubernetes_cluster_role_binding", "clusterRole": "test-reader"}) is None
    assert isinstance(parse_action_rule(rule({"type": "exact_actions", "actions": {"github": ["x"]}})), ExactActions)


@pytest.mark.parametrize("selector", [None, "caller"])
def test_execution_profile_selector(selector: str | None) -> None:
    policy: dict[str, JsonValue] = {"type": "exact_actions", "actions": {"sessions": ["change_model"]}}
    parsed = parse_action_rule(rule({**policy, "executionProfileId": selector}))
    assert isinstance(parsed, ExactActions)
    assert parsed.execution_profile_id == selector
    if selector is None:
        assert parsed == parse_action_rule(rule(policy))


def test_typed_caller_identity_grant_has_no_profile_or_actions() -> None:
    assert parse_action_grant({"autoApprove": {"callerIdentity": {}}}) == parse_action_rule(
        rule({"type": "caller_identity"})
    )
    with pytest.raises(ValidationError, match="executionProfileId"):
        parse_action_grant({"autoApprove": {"callerIdentity": {}, "executionProfileId": "caller"}})


def test_typed_grant_preserves_profile_and_rejects_multiple_evaluators() -> None:
    policy: dict[str, JsonValue] = {
        "actions": {"sessions": ["change_model"]},
        "executionProfileId": "caller",
        "exactActions": {},
    }
    exact = parse_action_grant({"autoApprove": policy})
    assert isinstance(exact, ExactActions)
    assert exact.execution_profile_id == "caller"
    with pytest.raises(ValueError, match="one evaluator"):
        parse_action_grant({"autoApprove": {**policy, "argumentSchema": {"type": "object"}}})
    with pytest.raises(ValidationError, match="not a valid JSON Schema"):
        parse_action_grant({"autoApprove": {"actions": policy["actions"], "argumentSchema": {"type": "bad"}}})


if __name__ == "__main__":
    pytest_bazel.main()
