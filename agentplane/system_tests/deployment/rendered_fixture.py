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


class SandboxRuntime(StrEnum):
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


@dataclass(frozen=True)
class McpInputs:
    """Dex's TLS for the MCP fixtures, as PEM: the CA its clients trust, and the certificate and key it
    signs for `McpFixtures.dex_host`; and the loopback origins the test process reaches the app and MCP edge
    at. OAuth issuers and enrollment links allow HTTP only on loopback."""

    dex_ca_cert: str
    dex_cert: str
    dex_key: str
    mcp_edge_origin: str
    app_origin: str


# The external MCP acceptance-test caller: an Identity created through PolicyService at stack setup, granted this PolicySet.
MCP_EDGE_TEST_CALLER = "mcp-edge-test-caller"
MCP_EDGE_TEST_POLICY = "mcp-edge-test-caller-session-delegation"

MCP_PLACEHOLDERS = McpInputs(
    dex_ca_cert="k3s-env-placeholder-dex-ca-cert",
    dex_cert="k3s-env-placeholder-dex-cert",
    dex_key="k3s-env-placeholder-dex-key",
    mcp_edge_origin="http://k3s-env-placeholder-mcp-edge-origin.invalid",
    app_origin="http://k3s-env-placeholder-app-origin.invalid",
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


class DexPasswordGrant(BaseModel):
    """The app's Dex client and the test operator's Dex password, which the stack exchanges at Dex for the
    operator's ID token. Test values, rendered into the fixture's Secrets as well."""

    issuer: str
    client_id: str
    client_secret: str
    username: str
    password: str


class BrowserService(BaseModel):
    """A Service the test process reaches by the names OIDC redirects carry."""

    name: str
    host: str
    fqdn: str


class McpFixtures(BaseModel):
    """Dex and the MCP servers, as rendered: the name Dex's certificate is for, the Secret with the
    operator's login, the grant for the operator's API token, and the app and MCP edge names and ports,
    reached through port-forwards from `McpInputs.app_origin` and `McpInputs.mcp_edge_origin`."""

    dex_host: str
    operator_secret: str
    operator_token_grant: DexPasswordGrant
    mcp_edge_service: str
    mcp_edge_port: int
    app_service: str
    app_port: int


class RenderedFixture(BaseModel):
    backend: Backend
    runtime: SandboxRuntime
    central_sampler: bool = False
    shared_control_plane: bool = False
    namespace: str
    app_origin: str | None
    browser_services: list[BrowserService]
    mcp_fixtures: McpFixtures | None
    # None: the app pins no key; in MCP fixtures Dex issues the operator's token (`operator_token_grant`).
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
    fixture: RenderedFixture,
    inputs: RuntimeInputs,
    models: Models,
    mcp: McpInputs | None,
    operator_token_key: str | None,
) -> RenderedFixture:
    replacements = dict(zip(asdict(PLACEHOLDERS).values(), asdict(inputs).values(), strict=True))
    if (fixture.mcp_fixtures is None) != (mcp is None):
        raise ValueError(f"{fixture.mcp_fixtures=} does not match {mcp is None=}")
    if mcp is not None:
        replacements |= dict(zip(asdict(MCP_PLACEHOLDERS).values(), asdict(mcp).values(), strict=True))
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
    return fixture.model_copy(
        update={
            "objects": _replace(fixture.objects, replacements),
            "app_origin": _replace(fixture.app_origin, replacements) if fixture.app_origin is not None else None,
        }
    )
