from __future__ import annotations

import textwrap
from pathlib import Path

import pytest
import pytest_bazel
from pydantic import AnyHttpUrl, ValidationError

from mcp_infra.authentik_auth.config import AuthentikAuthConfig
from x.mcp_oauth_facade.config import FacadeSettings, HttpUpstream, StaticBearerClientAuth, StdioUpstream
from x.mcp_oauth_facade.tool_filter import ToolFilter


def _auth() -> AuthentikAuthConfig:
    return AuthentikAuthConfig(
        oidc_issuer="https://auth.example.com/application/o/test/",
        oidc_client_id="id",
        oidc_client_secret="secret",
        public_base_url="https://test.example.com",
    )


def test_env_loading_stdio(monkeypatch) -> None:
    monkeypatch.setenv("MCP_FACADE_AUTH__OIDC_ISSUER", "https://auth.example.com/application/o/test/")
    monkeypatch.setenv("MCP_FACADE_AUTH__OIDC_CLIENT_ID", "id")
    monkeypatch.setenv("MCP_FACADE_AUTH__OIDC_CLIENT_SECRET", "secret")
    monkeypatch.setenv("MCP_FACADE_AUTH__PUBLIC_BASE_URL", "https://test.example.com")
    monkeypatch.setenv("MCP_FACADE_UPSTREAM__KIND", "stdio")
    monkeypatch.setenv("MCP_FACADE_UPSTREAM__COMMAND", '["/upstream/node","/upstream/build/index.js"]')
    monkeypatch.setenv("MCP_FACADE_FACADE_NAME", "Test Facade")
    settings = FacadeSettings()
    assert isinstance(settings.upstream, StdioUpstream)
    assert settings.upstream.command == ["/upstream/node", "/upstream/build/index.js"]


@pytest.fixture
def http_env(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("MCP_FACADE_CLIENT_AUTH__STATIC_BEARER", "ro-token")
    monkeypatch.setenv("MCP_FACADE_UPSTREAM__KIND", "http")
    monkeypatch.setenv("MCP_FACADE_UPSTREAM__URL", "http://upstream.example.test:8263/mcp")
    monkeypatch.setenv("MCP_FACADE_UPSTREAM__BEARER_TOKEN", "pat")


def test_static_bearer_client_auth_with_tool_filter(http_env: None, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("MCP_FACADE_FACADE_NAME", "Tana MCP (read-only)")
    monkeypatch.setenv("MCP_FACADE_TOOLS__ALLOW", '["search_nodes","read_node"]')
    settings = FacadeSettings()
    assert settings.auth is None
    assert settings.client_auth == StaticBearerClientAuth(static_bearer="ro-token")
    assert settings.tools == ToolFilter(allow={"search_nodes", "read_node"})


def test_requires_an_auth_mode() -> None:
    with pytest.raises(ValidationError):
        FacadeSettings(upstream=HttpUpstream(url=AnyHttpUrl("http://upstream.svc:8263/mcp")), facade_name="x")


def test_rejects_both_auth_modes() -> None:
    with pytest.raises(ValidationError):
        FacadeSettings(
            auth=_auth(),
            client_auth=StaticBearerClientAuth(static_bearer="t"),
            upstream=HttpUpstream(url=AnyHttpUrl("http://upstream.svc:8263/mcp")),
            facade_name="x",
        )


def test_yaml_config_file_provides_structured_fields(
    http_env: None, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    config_file = tmp_path / "config.yaml"
    config_file.write_text(
        textwrap.dedent("""
            facade_name: Tana MCP (read-only)
            tools:
              allow:
                - search_nodes
                - read_node
        """)
    )
    monkeypatch.setenv("MCP_FACADE_CONFIG_FILE", str(config_file))
    settings = FacadeSettings()
    # Structured config from YAML; secrets + upstream from env; merged into one model.
    assert settings.facade_name == "Tana MCP (read-only)"
    assert settings.tools == ToolFilter(allow={"search_nodes", "read_node"})
    assert isinstance(settings.upstream, HttpUpstream)
    assert settings.upstream.bearer_token == "pat"
    assert settings.client_auth == StaticBearerClientAuth(static_bearer="ro-token")


def test_env_overrides_yaml_config_file(http_env: None, tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    config_file = tmp_path / "config.yaml"
    config_file.write_text("facade_name: From YAML\n")
    monkeypatch.setenv("MCP_FACADE_CONFIG_FILE", str(config_file))
    monkeypatch.setenv("MCP_FACADE_FACADE_NAME", "From env")
    assert FacadeSettings().facade_name == "From env"


def test_missing_tool_policy_file_blocks_startup(
    http_env: None, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    # Even a complete environment must not start an unfiltered facade if its policy file is missing.
    monkeypatch.setenv("MCP_FACADE_FACADE_NAME", "Read only")
    monkeypatch.setenv("MCP_FACADE_CONFIG_FILE", str(tmp_path / "missing.yaml"))
    with pytest.raises(FileNotFoundError):
        FacadeSettings()


if __name__ == "__main__":
    pytest_bazel.main()
