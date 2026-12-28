"""Validate typed auto-approval grants during cdk8s synthesis."""

from __future__ import annotations

from collections.abc import Mapping

from pydantic import JsonValue, TypeAdapter

from agentplane.action_service.policies.registry import Policy

_POLICY = TypeAdapter(Policy)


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
    return _POLICY.validate_python({"type": kind, **common, **params})
