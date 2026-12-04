"""Client for the bearer-authenticated in-cluster aiquota API."""

import socket
import ssl
from dataclasses import dataclass, field

import httpx

from aiquota.render.view_model import AllQuotasView

QUOTAS_PATH = "/v1/quotas"


class MissingBearerTokenError(ValueError):
    pass


def summarize_remote_error(exc: Exception) -> str:
    """Describe the failed request without exposing response bodies or URLs."""
    if isinstance(exc, MissingBearerTokenError):
        return "AIQuota API bearer token is not configured"
    if isinstance(exc, (httpx.InvalidURL, httpx.UnsupportedProtocol)):
        return "AIQuota server URL is invalid"
    if isinstance(exc, httpx.HTTPStatusError):
        status = exc.response.status_code
        if status == 401:
            return "AIQuota server rejected authentication (HTTP 401)"
        if status == 403:
            return "AIQuota server denied access (HTTP 403)"
        return f"AIQuota server returned HTTP {status}"
    if isinstance(exc, httpx.ConnectTimeout):
        return "Timed out connecting to the AIQuota server"
    if isinstance(exc, httpx.ReadTimeout):
        return "Timed out waiting for the AIQuota server response"
    if isinstance(exc, httpx.WriteTimeout):
        return "Timed out sending the AIQuota request"
    if isinstance(exc, httpx.PoolTimeout):
        return "Timed out waiting for an available connection"
    if isinstance(exc, (httpx.ConnectError, OSError)):
        cause: BaseException | None = exc
        seen: set[int] = set()
        while cause is not None and id(cause) not in seen:
            seen.add(id(cause))
            if isinstance(cause, socket.gaierror):
                return "Could not resolve the AIQuota server hostname"
            if isinstance(cause, ssl.SSLCertVerificationError):
                return "AIQuota server certificate verification failed"
            if isinstance(cause, ConnectionRefusedError):
                return "AIQuota server refused the connection"
            cause = cause.__cause__ or cause.__context__
        return "Could not connect to the AIQuota server"
    if isinstance(exc, httpx.TimeoutException):
        return "AIQuota request timed out"
    if isinstance(exc, (httpx.ReadError, httpx.WriteError, httpx.RemoteProtocolError)):
        return "Connection to the AIQuota server was interrupted"
    if isinstance(exc, httpx.ProxyError):
        return "Could not connect through the configured proxy"
    if isinstance(exc, httpx.HTTPError):
        return "AIQuota request failed"
    if isinstance(exc, ValueError):
        return "AIQuota response or configuration is invalid"
    return "AIQuota request failed"


@dataclass(frozen=True)
class QuotaAPIClient:
    """Fetch normalized quotas without exposing provider credentials locally."""

    url: str
    bearer_token: str | None = field(repr=False)
    timeout: float = 5.0

    async def fetch(self) -> AllQuotasView:
        token = self.bearer_token
        if not token:
            raise MissingBearerTokenError("aiquota API bearer token is empty")

        async with httpx.AsyncClient(timeout=self.timeout) as client:
            response = await client.get(
                f"{self.url.rstrip('/')}{QUOTAS_PATH}", headers={"Authorization": f"Bearer {token}"}
            )
        response.raise_for_status()
        return AllQuotasView.model_validate_json(response.content)
