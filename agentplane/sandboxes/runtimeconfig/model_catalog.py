"""Deployment-published runtime choices shared by the app and target discovery."""

from __future__ import annotations

from enum import StrEnum

from pydantic import BaseModel, ConfigDict, Field, model_validator

from agentplane.env.runtime.harness import Harness
from agentplane.sandboxes.runtimeconfig import catalog_pb2


class Provenance(StrEnum):
    DEPLOYMENT_CONFIG = "DEPLOYMENT_CONFIG"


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


class ModelCatalog(BaseModel):
    """Configured model routes and the harnesses that can use them."""

    model_config = ConfigDict(extra="forbid")

    models: list[ModelOption]
    harnesses: dict[Harness, list[str]]

    @model_validator(mode="after")
    def _check_consistency(self) -> ModelCatalog:
        ids = [option.model for option in self.models]
        if len(ids) != len(set(ids)):
            raise ValueError(f"ModelCatalog.models has duplicate model ids: {ids}")
        known = set(ids)
        for option in self.models:
            if len(option.reasoning_efforts) != len(set(option.reasoning_efforts)):
                raise ValueError(f"Model {option.model!r} has duplicate reasoning efforts")
            if (
                option.default_reasoning_effort is not None
                and option.default_reasoning_effort not in option.reasoning_efforts
            ):
                raise ValueError(
                    f"Model {option.model!r} default reasoning effort {option.default_reasoning_effort!r} "
                    f"is not in reasoning_efforts {option.reasoning_efforts}"
                )
        for harness, referenced in self.harnesses.items():
            if unknown := [model for model in referenced if model not in known]:
                raise ValueError(f"{harness} references models outside ModelCatalog.models: {unknown}")
        return self

    def config(self) -> catalog_pb2.ModelCatalog:
        message = catalog_pb2.ModelCatalog(models=[option.config() for option in self.models])
        for harness, models in self.harnesses.items():
            message.harnesses[harness].extend(models)
        return message


class TemplateRuntimeConfig(BaseModel):
    """Facts tied to one template actually rendered by deployment config."""

    model_config = ConfigDict(extra="forbid")

    workspace_root: str | None = None
    workspace_provenance: Provenance | None = None
    workspace_root_enforced: bool = False
    creates_missing_cwd: bool = False

    def config(self) -> catalog_pb2.TemplateRuntimeConfig:
        return catalog_pb2.TemplateRuntimeConfig(
            workspace_root=self.workspace_root,
            workspace_provenance=self.workspace_provenance,
            workspace_root_enforced=self.workspace_root_enforced,
            creates_missing_cwd=self.creates_missing_cwd,
        )


class Catalog(BaseModel):
    """Runtime offers plus the templates to which deployment guidance applies."""

    # CLEANUP(added 2026-12-16): Delete these models once the app's settings come from its config.proto
    #   (agentplane/sandboxes/runtimeconfig/catalog.proto holds `Catalog`); `config()` bridges until then.
    model_config = ConfigDict(extra="forbid")

    models: ModelCatalog
    templates: dict[str, TemplateRuntimeConfig]

    def config(self) -> catalog_pb2.Catalog:
        return catalog_pb2.Catalog(
            models=self.models.config(),
            templates={name: template.config() for name, template in self.templates.items()},
        )


WORKSPACE_ROOT = "/state/workspaces"
