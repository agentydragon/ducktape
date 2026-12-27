"""Check the generated Go wire format against the actual HA command handlers."""

import json
import os
import subprocess

import pytest_bazel

from cluster.providers.homeassistant.internal.haws.generate import COMMANDS
from homeassistant.components.websocket_api import auth, messages


def test_ha_accepts_go_messages() -> None:
    handshake, *requests = json.loads(subprocess.check_output([os.environ["EXAMPLES_BIN"]]))
    auth.AUTH_MESSAGE_SCHEMA(handshake)
    assert handshake["access_token"] == "example"
    by_type = {request["type"]: request for request in requests}
    assert len(by_type) == len(requests) == len(COMMANDS)
    by_name = {}
    for name, handler in COMMANDS.items():
        request = by_name[name] = by_type[handler._ws_command]
        messages.MINIMAL_MESSAGE_SCHEMA(request)
        schema = handler._ws_schema
        if schema is False:
            assert request.keys() == {"type", "id"}
        else:
            schema(request)

    assert by_name["UpdateUser"]["local_only"] is False
    assert by_name["UpdateUser"]["group_ids"] == []
    assert "local_only" not in by_name["CreateUser"]
    assert "client_icon" not in by_name["CreateLongLivedAccessToken"]
    assert by_name["UpdateCore"]["latitude"] == by_name["UpdateCore"]["longitude"] == 0
    assert "time_zone" not in by_name["UpdateCore"]


if __name__ == "__main__":
    pytest_bazel.main()
