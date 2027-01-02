"""Unsigned token fixtures for consumers that only inspect metadata."""

import base64
import json


def stub_jwt(claims: dict[str, object]) -> str:
    payload = base64.urlsafe_b64encode(json.dumps(claims).encode()).rstrip(b"=").decode()
    return f"header.{payload}.sig"
