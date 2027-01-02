"""Read rotation metadata from JWTs. These claims are not proof of identity."""

import base64
import json
from typing import Any


def unverified_claims(token: str, *, name: str) -> dict[str, Any]:
    """Reject malformed payloads without including token contents in diagnostics."""
    try:
        _, segment, _ = token.split(".")
        padded = segment + "=" * (-len(segment) % 4)
        payload = json.loads(base64.b64decode(padded, altchars=b"-_", validate=True))
    except ValueError:
        payload = None
    if not isinstance(payload, dict):
        raise RuntimeError(f"{name}: invalid JWT payload")
    return payload
