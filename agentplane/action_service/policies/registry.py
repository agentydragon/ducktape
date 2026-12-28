"""The `type`-discriminated union of Action policy models that a set's lists hold."""

from __future__ import annotations

from typing import Annotated, Literal

from pydantic import Field

from agentplane.action_service.models import PolicyKind
from agentplane.action_service.policies import (
    argument_schema,
    exact_actions,
    github_public_repository,
    github_repository,
    home_assistant_entity_control,
)
from agentplane.action_service.policies.kind import Spec


class CallerIdentity(Spec):
    type: Literal[PolicyKind.CALLER_IDENTITY]


Policy = Annotated[
    CallerIdentity
    | exact_actions.ExactActions
    | argument_schema.ArgumentSchema
    | github_repository.GitHubRepository
    | github_public_repository.GitHubPublicRepository
    | home_assistant_entity_control.HomeAssistantEntityControl,
    Field(discriminator="type"),
]
