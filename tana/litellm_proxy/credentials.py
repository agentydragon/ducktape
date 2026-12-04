"""Firebase refresh-token lookup and id-token exchange for the Tana provider."""

from __future__ import annotations

import base64
import json
import subprocess
from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path

import httpx

from tana.litellm_proxy.config import TanaProxyConfig, TanaProxyError


@dataclass(frozen=True)
class FreshTokens:
    id_token: str
    refresh_token: str
    expires_in: int


Runner = Callable[[list[str]], subprocess.CompletedProcess[str]]


def _run_command(args: list[str]) -> subprocess.CompletedProcess[str]:
    return subprocess.run(args, check=True, capture_output=True, text=True)


def _secret_ref_parts(secret_ref: str) -> tuple[str, str]:
    if "/" not in secret_ref:
        raise TanaProxyError(f"TANA_FIREBASE_REFRESH_TOKEN_SECRET must be namespace/name, got {secret_ref!r}")
    namespace, name = secret_ref.split("/", 1)
    if not namespace or not name:
        raise TanaProxyError(f"TANA_FIREBASE_REFRESH_TOKEN_SECRET must be namespace/name, got {secret_ref!r}")
    return namespace, name


def read_refresh_token_from_config(cfg: TanaProxyConfig, runner: Runner = _run_command) -> str:
    if cfg.refresh_token:
        return cfg.refresh_token.strip()
    if cfg.refresh_token_file:
        with Path(cfg.refresh_token_file).open(encoding="utf-8") as token_file:
            return token_file.read().strip()

    namespace, name = _secret_ref_parts(cfg.refresh_token_secret)
    try:
        completed = runner(["kubectl", "get", "secret", "-n", namespace, name, "-o", "json"])
    except FileNotFoundError as exc:
        raise TanaProxyError(
            "kubectl is required when TANA_FIREBASE_REFRESH_TOKEN or TANA_FIREBASE_REFRESH_TOKEN_FILE is not set"
        ) from exc
    except subprocess.CalledProcessError as exc:
        stderr = exc.stderr.strip() if exc.stderr else str(exc)
        raise TanaProxyError(f"failed to read Kubernetes secret {namespace}/{name}: {stderr}") from exc

    try:
        secret = json.loads(completed.stdout)
        encoded = secret["data"][cfg.refresh_token_secret_key]
        return base64.b64decode(encoded).decode("utf-8").strip()
    except (KeyError, ValueError, json.JSONDecodeError) as exc:
        raise TanaProxyError(
            f"Kubernetes secret {namespace}/{name} is missing data key {cfg.refresh_token_secret_key!r}"
        ) from exc


def _decode_refresh_token_response(response: httpx.Response) -> FreshTokens:
    try:
        response.raise_for_status()
    except httpx.HTTPStatusError as exc:
        raise TanaProxyError(
            f"Firebase refresh-token exchange failed with HTTP {response.status_code}: {body_snippet(response)}"
        ) from exc
    data = response.json()
    return FreshTokens(
        id_token=data["id_token"], refresh_token=data["refresh_token"], expires_in=int(data["expires_in"])
    )


async def refresh_id_token_once(http: httpx.AsyncClient, firebase_api_key: str, refresh_token: str) -> FreshTokens:
    response = await http.post(
        "https://securetoken.googleapis.com/v1/token",
        params={"key": firebase_api_key},
        data={"grant_type": "refresh_token", "refresh_token": refresh_token},
    )
    return _decode_refresh_token_response(response)


def refresh_id_token_once_sync(http: httpx.Client, firebase_api_key: str, refresh_token: str) -> FreshTokens:
    response = http.post(
        "https://securetoken.googleapis.com/v1/token",
        params={"key": firebase_api_key},
        data={"grant_type": "refresh_token", "refresh_token": refresh_token},
    )
    return _decode_refresh_token_response(response)


def body_snippet(response: httpx.Response) -> str:
    body = response.text.strip().replace("\n", " ")
    if len(body) > 500:
        return f"{body[:500]}..."
    return body
