"""Signed browser sessions for tests that start after OIDC login."""

import base64
import json
import time

from itsdangerous import TimestampSigner
from pydantic import SecretStr

from util.oidc_login import LoginSession


def login_cookie(
    secret: SecretStr, *, issuer: str, subject: str, username: str, expires_at: float | None = None
) -> str:
    """Return the cookie value. Each app owns its cookie name and the identity it admits."""
    session = LoginSession(
        issuer=issuer,
        subject=subject,
        username=username,
        expires_at=time.time() + 600 if expires_at is None else expires_at,
    )
    return sign_user_payload(secret, session.model_dump())


def sign_user_payload(secret: SecretStr, user: dict[str, object]) -> str:
    """Match Starlette SessionMiddleware even for deliberately malformed login payloads."""
    data = base64.b64encode(json.dumps({"user": user}).encode())
    return TimestampSigner(secret.get_secret_value()).sign(data).decode()
