"""Offline checks that the external MCP client keeps SDK transport details out of failures."""

import httpx
import pytest
import pytest_bazel

from agentplane.system_tests.driver.mcp_connection import ExternalMCPSession, LoginBlockedError


class _FailedMcpSession:
    async def list_tools(self) -> None:
        raise httpx.ConnectError("must-not-appear-in-error-output")

    async def call_tool(self, _name: str, *, arguments: dict[str, object] | None = None) -> None:
        raise httpx.ConnectError("must-not-appear-in-error-output")


@pytest.mark.parametrize("method", ["list_tools", "call_tool"])
async def test_external_mcp_client_withholds_sdk_transport_errors(
    method: str, capsys: pytest.CaptureFixture[str]
) -> None:
    session = ExternalMCPSession(_FailedMcpSession())
    request = session.list_tools() if method == "list_tools" else session.call_tool("get_action_policy", arguments={})
    with pytest.raises(LoginBlockedError) as caught:
        await request
    assert "must-not-appear-in-error-output" not in str(caught.value)
    assert capsys.readouterr() == ("", "")


if __name__ == "__main__":
    pytest_bazel.main()
