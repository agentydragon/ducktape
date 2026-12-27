"""The fixture chart as the build renders it (`render_fixture.py`), filled in with what only the action knows.

Rendering imports the cdk8s chart code, which starts Node and compiles thousands of modules; at build time
that runs once and is cached, instead of in every k3s test action. Each runtime value is rendered as a
placeholder that is valid where it stands, so the chart's own checks accept it, and that occurs nowhere
else; `fill` replaces it in every string. A placeholder must stay a whole value or a plain substring:
a PEM placed inside serialized text (YAML in a ConfigMap) would not survive the replacement.
"""

from dataclasses import asdict, dataclass
from enum import StrEnum
from pathlib import Path
from typing import Any

from pydantic import BaseModel


@dataclass(frozen=True)
class PublicLiteLLM:
    """LLM ingress forwards to the public LiteLLM with this virtual key."""

    key: str


@dataclass(frozen=True)
class LocalModel:
    """LLM ingress forwards, keyless, to a process on the node: the test's scripted model."""

    url: str


Models = PublicLiteLLM | LocalModel


class Backend(StrEnum):
    """What LLM ingress forwards to; the chart differs by it, so the build renders one manifest each."""

    LOCAL_MODEL = "local-model"
    PUBLIC_LITELLM = "public-litellm"


class EnvironmentRuntime(StrEnum):
    """The deployment's lifecycle implementation, independent of test scenarios."""

    POD = "pod"
    KUBEVIRT = "kubevirt"
    FIRECRACKER = "firecracker"


@dataclass(frozen=True)
class RuntimeInputs:
    ca_cert: str
    ca_key: str
    system_roots: str
    cluster_ca: str


PLACEHOLDERS = RuntimeInputs(
    ca_cert="k3s-env-placeholder-egress-ca-cert",
    ca_key="k3s-env-placeholder-egress-ca-key",
    system_roots="k3s-env-placeholder-system-roots",
    cluster_ca="k3s-env-placeholder-cluster-ca",
)


MODEL_PLACEHOLDERS: dict[Backend, Models] = {
    Backend.LOCAL_MODEL: LocalModel(url="http://k3s-env-placeholder-model.invalid:4000"),
    Backend.PUBLIC_LITELLM: PublicLiteLLM(key="k3s-env-placeholder-litellm-key"),
}
# Stands for the stack's operator-token public key: 43 base64url characters, an Ed25519 key's length.
OPERATOR_TOKEN_KEY_PLACEHOLDER = "k3s-env-placeholder-operator-token-key-0000"


class OperatorTokenIssuer(BaseModel):
    """The app trusts ID tokens from `issuer` under a key the stack generates and pins in place of
    `OPERATOR_TOKEN_KEY_PLACEHOLDER`; the test process signs them. No issuer runs."""

    issuer: str
    audience: str
    subject: str
    username: str


class SelectedModelIds(BaseModel):
    """The first route selected for each runtime harness in this fixture."""

    claude: str
    codex: str
    central_sampler: str | None = None


class BrowserService(BaseModel):
    """A Service the test process reaches by the names OIDC redirects carry."""

    name: str
    host: str
    fqdn: str


class RenderedFixture(BaseModel):
    backend: Backend
    runtime: EnvironmentRuntime
    central_sampler: bool = False
    namespace: str
    app_origin: str | None
    browser_services: list[BrowserService]
    # Test callers use these IDs to select a model configured by this rendered fixture.
    # Synthetic stack fixtures may omit them when they do not create model-backed sessions.
    selected_model_ids: SelectedModelIds | None = None
    # None: the fixture has no App.
    operator_tokens: OperatorTokenIssuer | None = None
    objects: list[dict[str, Any]]


def _replace(value: Any, replacements: dict[str, str]) -> Any:
    match value:
        case str():
            for placeholder, actual in replacements.items():
                value = value.replace(placeholder, actual)
            return value
        case list():
            return [_replace(item, replacements) for item in value]
        case dict():
            return {key: _replace(item, replacements) for key, item in value.items()}
    return value


def read(rendered: Path) -> RenderedFixture:
    return RenderedFixture.model_validate_json(rendered.read_text())


def fill(
    fixture: RenderedFixture, inputs: RuntimeInputs, models: Models, operator_token_key: str | None
) -> RenderedFixture:
    replacements = dict(zip(asdict(PLACEHOLDERS).values(), asdict(inputs).values(), strict=True))
    if (fixture.operator_tokens is None) != (operator_token_key is None):
        raise ValueError(f"{fixture.operator_tokens=} does not match {operator_token_key is None=}")
    if operator_token_key is not None:
        replacements[OPERATOR_TOKEN_KEY_PLACEHOLDER] = operator_token_key
    match MODEL_PLACEHOLDERS[fixture.backend], models:
        case LocalModel(url=placeholder), LocalModel(url=url):
            replacements[placeholder] = url
        case PublicLiteLLM(key=placeholder), PublicLiteLLM(key=key):
            replacements[placeholder] = key
        case _:
            raise ValueError(f"{fixture.backend=} is not rendered for {models=}")
    return fixture.model_copy(update={"objects": _replace(fixture.objects, replacements)})
