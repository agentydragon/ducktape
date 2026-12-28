"""Action Service constants and validation for auto-approval PolicySet rules.

`parse_action_grant` validates one rule during cdk8s synthesis. The Go runtime reads the PolicySets and
derives missing, refused and resolved-set diagnostics from the same index used for admission.
"""

from __future__ import annotations

from collections.abc import Mapping
from typing import Literal

from pydantic import JsonValue

from agentplane.action_service.policies.kind import Spec
from agentplane.action_service.policies.registry import Policy

ACTION_RULE_TYPE = "action_auto_approve"


class AutoApproveRule(Spec):
    """A PolicySet rule this service reads: a request `policy` matches is auto-approved."""

    type: Literal["action_auto_approve"]
    policy: Policy


def parse_action_rule(raw: Mapping[str, JsonValue]) -> Policy | None:
    """A PolicySet rule's auto-approve policy, or None for another reader's rule type."""
    if raw["type"] != ACTION_RULE_TYPE:
        return None
    return AutoApproveRule.model_validate(raw).policy


def parse_action_grant(raw: Mapping[str, JsonValue]) -> Policy | None:
    """Validate a typed approval using the existing strict evaluator models."""
    if "autoApprove" not in raw:
        return None
    policy = raw["autoApprove"]
    if len(raw) != 1 or not isinstance(policy, dict):
        raise ValueError("expected a single autoApprove grant")
    fields = dict(policy)
    common = {k: fields.pop(k) for k in ("actions", "executionProfileId") if k in fields}
    if len(fields) != 1:
        raise ValueError("expected one evaluator")
    [(name, inputs)] = fields.items()
    if not isinstance(inputs, dict):
        raise ValueError("expected evaluator parameters")
    kind = {
        "callerIdentity": "caller_identity",
        "exactActions": "exact_actions",
        "githubRepository": "github_repository",
        "argumentSchema": "argument_schema",
        "githubPublicRepository": "github_public_repository",
        "homeAssistantEntityControl": "home_assistant_entity_control",
    }.get(name)
    if kind is None:
        raise ValueError(f"unknown evaluator: {name}")
    params = {"schema": inputs} if name == "argumentSchema" else inputs
    if {"actions", "executionProfileId", "type"}.intersection(params):
        raise ValueError("unexpected evaluator fields")
    return AutoApproveRule.model_validate(
        {"type": ACTION_RULE_TYPE, "policy": {"type": kind, **common, **params}}
    ).policy
