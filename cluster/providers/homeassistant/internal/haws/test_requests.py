"""Check the generated Go wire format against the actual HA command handlers."""

import json
import os
import subprocess
from typing import Any

import pytest_bazel

from homeassistant.components import auth
from homeassistant.components.config import auth as config_auth


def validate(handler: Any, message: dict[str, Any]) -> None:
    assert message["type"] == handler._ws_command
    handler._ws_schema(message)


def test_ha_accepts_go_messages() -> None:
    token, clear, restrict = json.loads(subprocess.check_output([os.environ["EXAMPLES_BIN"]]))
    validate(auth.websocket_create_long_lived_access_token, token)
    validate(config_auth.websocket_update, clear)
    validate(config_auth.websocket_update, restrict)
    assert clear["local_only"] is False
    assert clear["group_ids"] == []
    assert "local_only" not in restrict
    assert "client_icon" not in token


if __name__ == "__main__":
    pytest_bazel.main()
