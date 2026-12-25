"""Client for the bearer-authenticated in-cluster aiquota API."""

from dataclasses import dataclass, field

import httpx

from aiquota.render.view_model import AllQuotasView

QUOTAS_PATH = "/api/quota/v1/quotas"

# An HTTPX LocalProtocolError can include the raw Authorization header.
# TODO: Consider reporting this credential exposure upstream.
LOCAL_PROTOCOL_ERROR_MESSAGE = "Invalid AIQuota HTTP request. Check the remote API URL and bearer token."


@dataclass(frozen=True)
class QuotaAPIClient:
    """Fetch normalized quotas without exposing provider credentials locally."""

    url: str
    bearer_token: str | None = field(repr=False)
    timeout: float = 5.0

    async def fetch(self) -> AllQuotasView:
        if not self.bearer_token:
            raise ValueError("aiquota API bearer token is empty")

        try:
            async with httpx.AsyncClient(timeout=self.timeout) as client:
                response = await client.get(
                    f"{self.url.rstrip('/')}{QUOTAS_PATH}", headers={"Authorization": f"Bearer {self.bearer_token}"}
                )
        except httpx.LocalProtocolError:
            pass
        else:
            response.raise_for_status()
            return AllQuotasView.model_validate_json(response.content)
        # Raise outside the handler so the original exception is absent from __context__.
        raise httpx.LocalProtocolError(LOCAL_PROTOCOL_ERROR_MESSAGE) from None
