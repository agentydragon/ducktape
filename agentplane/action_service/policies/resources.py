"""Action Service constants and validation for auto-approval PolicySet rules.

`parse_action_rule` validates one rule during cdk8s synthesis. The Go runtime reads the PolicySets and
derives missing, refused and resolved-set diagnostics from the same index used for admission.
"""

from __future__ import annotations

from collections.abc import Mapping
from typing import Literal

from pydantic import JsonValue, model_validator

from agentplane.action_service.policies.kind import Spec
from agentplane.action_service.policies.registry import Policy

ACTION_RULE_TYPE = "action_auto_approve"
PROFILE_ACTION_RULE_TYPE = "action_auto_approve_profile"


class AutoApproveRule(Spec):
    """A PolicySet rule this service reads: a request `policy` matches is auto-approved."""

    type: Literal["action_auto_approve", "action_auto_approve_profile"]
    policy: Policy

    @model_validator(mode="after")
    def _profile_matches_rule_type(self) -> AutoApproveRule:
        if (self.type == PROFILE_ACTION_RULE_TYPE) != (self.policy.execution_profile_id is not None):
            raise ValueError("executionProfileId is required only on an action_auto_approve_profile rule")
        return self


def parse_action_rule(raw: Mapping[str, JsonValue]) -> Policy | None:
    """A PolicySet rule's auto-approve policy, or None for another reader's rule type."""
    if raw["type"] not in (ACTION_RULE_TYPE, PROFILE_ACTION_RULE_TYPE):
        return None
    return AutoApproveRule.model_validate(raw).policy
