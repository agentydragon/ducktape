"""Deployment-published runtime choices shared by the app and target discovery."""

from __future__ import annotations

from typing import Annotated

from pydantic import BaseModel, ConfigDict, Field, PlainValidator, model_validator

from agentplane.controlplane.environments.runtimeconfig import catalog_pb2
from agentplane.proto import session_pb2


def _harness(value: object) -> object:
    """JSON and YAML name the harness; Python callers pass the enum value."""
    if isinstance(value, str):
        return session_pb2.Harness.Value(value)
    if isinstance(value, int):
        return session_pb2.Harness.Value(session_pb2.Harness.Name(value))
    raise ValueError(f"{value=} is not a Harness")


# A Pydantic field holding a `session_pb2.Harness`; its runtime wrapper is not a type Pydantic can validate.
HarnessField = Annotated[session_pb2.Harness, PlainValidator(_harness)]


class ModelOption(BaseModel):
    """One deployment-configured model offer."""

    model_config = ConfigDict(extra="forbid")

    model: str = Field(description="The route name a Session is created with; opaque to the operator.")
    display_name: str = Field(description='Short human name for the session form, e.g. "Sonnet 5".')
    reasoning_efforts: list[str] = Field(
        description="Reasoning effort values configured for this model; empty means unsupported."
    )
    default_reasoning_effort: str | None = Field(
        default=None, description="The initial reasoning effort selected for a new thread, when supported."
    )

    def config(self) -> catalog_pb2.ModelOption:
        return catalog_pb2.ModelOption(
            model=self.model,
            display_name=self.display_name,
            reasoning_efforts=self.reasoning_efforts,
            default_reasoning_effort=self.default_reasoning_effort,
        )


class RouteGroup(BaseModel):
    """An ordered picker section, independent of routing and harness eligibility."""

    model_config = ConfigDict(extra="forbid")

    id: str
    display_name: str
    models: list[str]


class ModelCatalog(BaseModel):
    """Configured model routes and the harnesses that can use them."""

    model_config = ConfigDict(extra="forbid")

    route_groups: list[RouteGroup] = Field(default_factory=list)
    models: list[ModelOption]
    harnesses: dict[HarnessField, list[str]]

    @model_validator(mode="after")
    def _check_known_models(self) -> ModelCatalog:
        """The one catalog rule `catalog.proto` leaves to Go and here; protovalidate checks the rest where the
        catalog is rendered (`cluster/cdk8s/config_format.py`) and loaded."""
        known = {option.model for option in self.models}
        for harness, referenced in self.harnesses.items():
            if unknown := [model for model in referenced if model not in known]:
                raise ValueError(
                    f"{session_pb2.Harness.Name(harness)} references models outside ModelCatalog.models: {unknown}"
                )
        return self

    def config(self) -> catalog_pb2.ModelCatalog:
        message = catalog_pb2.ModelCatalog(models=[option.config() for option in self.models])
        for group in self.route_groups:
            message.route_groups.add(id=group.id, display_name=group.display_name, models=group.models)
        for harness, models in self.harnesses.items():
            message.harnesses[session_pb2.Harness.Name(harness)].extend(models)
        return message


WORKSPACE_ROOT = "/state/workspaces"
