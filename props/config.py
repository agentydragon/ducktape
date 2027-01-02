"""Props configs loaded from `PROPS_CONFIG_FILE` and passed explicitly by entrypoints.

The backend and `props db recreate` sync model pricing, limits and routing into
`model_metadata`. The LLM proxy reads those fields from PostgreSQL and gets
upstream URLs and API-key environment variable names from this file.
"""

from __future__ import annotations

import os
import tomllib
from pathlib import Path
from typing import Annotated, Any, Literal

from pydantic import BaseModel, ConfigDict, Discriminator, Field, model_validator

from openai_utils.api_shape import LLMApiShape
from openai_utils.model_metadata import ModelMetadata as BaseModelMetadata

ENV_CONFIG_FILE = "PROPS_CONFIG_FILE"


class UpstreamConfig(BaseModel):
    """Configuration for an LLM upstream provider.

    Either url (static) or url_env (from environment) must be set.
    """

    model_config = ConfigDict(frozen=True)

    url: str | None = None
    url_env: str | None = None
    api_key_env: str

    @model_validator(mode="after")
    def check_url_or_url_env(self) -> UpstreamConfig:
        if self.url is None and self.url_env is None:
            raise ValueError("Either url or url_env must be set")
        if self.url is not None and self.url_env is not None:
            raise ValueError("Cannot set both url and url_env")
        return self


class CustomModelConfig(BaseModelMetadata):
    """Custom model configuration for non-OpenAI upstreams.

    Inherits pricing/limits fields from openai_utils.ModelMetadata.
    Adds upstream routing info (name, upstream reference, upstream model name).
    """

    model_config = ConfigDict(frozen=True)

    name: str
    upstream: str
    upstream_model: str
    api_shape: LLMApiShape = LLMApiShape.RESPONSES
    max_parallel_agents: int | None = None


class DockerExecutorConfig(BaseModel):
    model_config = ConfigDict(frozen=True)

    type: Literal["docker"] = "docker"
    extra_hosts: dict[str, str] = Field(default_factory=dict)


class KubernetesExecutorConfig(BaseModel):
    model_config = ConfigDict(frozen=True)

    type: Literal["kubernetes"] = "kubernetes"
    namespace: str
    kubeconfig: str | None = None
    image_pull_secret: str | None = None


ExecutorConfig = Annotated[DockerExecutorConfig | KubernetesExecutorConfig, Discriminator("type")]


class LLMProxyConfig(BaseModel):
    """Config-file slice for the proxy; model metadata comes from PostgreSQL."""

    model_config = ConfigDict(frozen=True)

    upstreams: dict[str, UpstreamConfig] = {}


class PropsConfig(LLMProxyConfig):
    backend_url: str
    # Base URL agents use for the LLM proxy (split out of the backend); agents get
    # OPENAI_BASE_URL = <llm_proxy_url>/v1. Required for agent runs: the backend
    # raises at startup if it's None (there is no backend_url fallback).
    llm_proxy_url: str | None = None
    grader_model: str | None = None
    agent_env: dict[str, str]
    models: list[CustomModelConfig] = []
    executor: ExecutorConfig = Field(default_factory=DockerExecutorConfig)
    auto_migrate: bool = False
    auto_sync_specimens: bool = False
    # Dev-only conveniences (never enable in the cluster deployment): logs the
    # admin token and a ready-to-use admin URL at startup.
    dev_mode: bool = False


def _read_config_file() -> dict[str, Any]:
    """Parse the TOML file at the path in PROPS_CONFIG_FILE env var."""
    path_str = os.environ.get(ENV_CONFIG_FILE)
    if not path_str:
        raise ValueError(f"{ENV_CONFIG_FILE} environment variable not set")
    return tomllib.loads(Path(path_str).read_text())


def load_config_from_env() -> PropsConfig:
    """Load props configuration from the path in PROPS_CONFIG_FILE env var."""
    return PropsConfig.model_validate(_read_config_file())


def load_proxy_config_from_env() -> LLMProxyConfig:
    """Load just the LLM-proxy slice (`upstreams`) of the PROPS_CONFIG_FILE config; API-only fields are ignored."""
    return LLMProxyConfig.model_validate(_read_config_file())
