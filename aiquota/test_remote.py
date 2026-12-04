import socket
import traceback
from datetime import UTC, datetime

import httpx
import pytest
import pytest_bazel
import respx

from aiquota.remote import QUOTAS_PATH, QuotaAPIClient
from aiquota.render.view_model import AllQuotasView

if __name__ == "__main__":
    pytest_bazel.main()


async def test_fetches_normalized_quotas_with_bearer_token() -> None:
    now = datetime.now(UTC).isoformat()
    body = {"providers": [], "fetched_at": now}

    with respx.mock() as mock:
        route = mock.get(f"https://aiquota.test{QUOTAS_PATH}").mock(return_value=httpx.Response(200, json=body))
        quotas = await QuotaAPIClient("https://aiquota.test", "api-bearer").fetch()

    assert isinstance(quotas, AllQuotasView)
    assert route.calls.last.request.headers["Authorization"] == "Bearer api-bearer"


@pytest.mark.parametrize("token", ["synthetic-token ", "synthetic-token\\segment\n"])
async def test_invalid_authorization_header_is_redacted(token: str, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("no_proxy", "127.0.0.1")
    # HTTPX connects before h11 validates the header. No server response is needed.
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        listener.listen()
        url = f"http://127.0.0.1:{listener.getsockname()[1]}"
        with pytest.raises(httpx.LocalProtocolError, match="Check the remote API URL and bearer token") as error:
            await QuotaAPIClient(url, token).fetch()

    assert error.value.__cause__ is None
    assert error.value.__context__ is None
    assert "synthetic-token" not in "".join(traceback.format_exception(error.value))
