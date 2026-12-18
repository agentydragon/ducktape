"""Tests for provision_matrix_users.py's Synapse admin registration."""

import hashlib
import hmac
import json
import logging
from collections.abc import Iterator
from contextlib import contextmanager

import httpx
import pytest
import pytest_bazel

from cluster.provisioners.matrix_user_provisioner.provision_matrix_users import (
    ADMIN_USERNAME,
    SERVER_NAME,
    SYNAPSE_URL,
    register_admin,
)

NONCE = "test-nonce"


@contextmanager
def _client(*responses: httpx.Response) -> Iterator[tuple[httpx.Client, list[httpx.Request]]]:
    queued = iter(responses)
    calls: list[httpx.Request] = []

    def respond(request: httpx.Request) -> httpx.Response:
        calls.append(request)
        return next(queued)

    with httpx.Client(transport=httpx.MockTransport(respond)) as client:
        yield client, calls


def test_register_admin_computes_hmac_and_posts_registration():
    with _client(
        httpx.Response(200, json={"nonce": NONCE}),
        httpx.Response(200, json={"user_id": f"@{ADMIN_USERNAME}:{SERVER_NAME}"}),
    ) as (client, calls):
        register_admin(client, "shared-secret", "adminpw")

        registration = calls[1]
        register_body = json.loads(registration.content)
        assert registration.method == "POST"
        assert str(registration.url) == f"{SYNAPSE_URL}/_synapse/admin/v1/register"
        expected_mac = hmac.new(
            b"shared-secret", f"{NONCE}\0{ADMIN_USERNAME}\0adminpw\0admin".encode(), hashlib.sha1
        ).hexdigest()
        assert register_body == {
            "nonce": NONCE,
            "username": ADMIN_USERNAME,
            "password": "adminpw",
            "admin": True,
            "mac": expected_mac,
        }


def test_register_admin_skips_when_already_registered(caplog: pytest.LogCaptureFixture):
    with _client(
        httpx.Response(200, json={"nonce": NONCE}),
        httpx.Response(400, json={"errcode": "M_USER_IN_USE", "error": "already taken"}),
    ) as (client, _):
        with caplog.at_level(logging.INFO):
            register_admin(client, "shared-secret", "adminpw")  # must not raise

        assert "already exists" in caplog.text


def test_register_admin_raises_on_unexpected_error():
    with (
        _client(
            httpx.Response(200, json={"nonce": NONCE}),
            httpx.Response(500, json={"errcode": "M_UNKNOWN", "error": "boom"}),
        ) as (client, _),
        pytest.raises(httpx.HTTPStatusError),
    ):
        register_admin(client, "shared-secret", "adminpw")


if __name__ == "__main__":
    pytest_bazel.main()
