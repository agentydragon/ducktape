"""Translate the supported HA WebSocket command schemas into Go requests at build time."""

import json
import re
import sys
from collections.abc import Iterator
from pathlib import Path
from typing import Any

import probatio

from homeassistant.components import auth
from homeassistant.components.config import auth as config_auth, auth_provider_homeassistant as local_auth, core
from homeassistant.components.http import websocket_api as http
from homeassistant.components.websocket_api import auth as ws_auth, commands
from homeassistant.helpers import config_validation as cv

# HA types these as plain callables, without the metadata attached by websocket_command.
COMMANDS: dict[str, Any] = {
    "CurrentUser": auth.websocket_current_user,
    "ListRefreshTokens": auth.websocket_refresh_tokens,
    "CreateLongLivedAccessToken": auth.websocket_create_long_lived_access_token,
    "DeleteRefreshToken": auth.websocket_delete_refresh_token,
    "ListUsers": config_auth.websocket_list,
    "CreateUser": config_auth.websocket_create,
    "UpdateUser": config_auth.websocket_update,
    "CreateLogin": local_auth.websocket_create,
    "ChangePassword": local_auth.websocket_admin_change_password,
    "GetHTTPConfig": http.websocket_get_config,
    "ConfigureHTTP": http.websocket_set_config,
    "PromoteHTTP": http.websocket_promote_config,
    "GetConfig": commands.handle_get_config,
    "UpdateCore": core.websocket_update_config,
}


def go_type(validator: object) -> str:
    if validator is cv.latitude or validator is cv.longitude:
        return "float64"
    # HA replaces the whole HTTP document. Round-trip even the settings we don't manage.
    if isinstance(validator, probatio.Any):
        empty, document = validator.validators
        if empty is None and isinstance(document, probatio.All) and document.validators[0] is http.HTTP_STORAGE_SCHEMA:
            return "map[string]any"
    if validator is str:
        return "string"
    if validator is int:
        return "int"
    if validator is bool:
        return "bool"
    if isinstance(validator, list) and len(validator) == 1:
        return "[]" + go_type(validator[0])
    raise ValueError(f"unsupported validator: {validator!r}")


def field_name(key: str) -> str:
    if not re.fullmatch(r"[a-z][a-z0-9]*(?:_[a-z0-9]+)*", key):
        raise ValueError(f"unsupported field name: {key!r}")
    return "".join({"id": "ID", "ids": "IDs"}.get(word, word.capitalize()) for word in key.split("_"))


def request(name: str, handler: Any) -> Iterator[str]:
    # HA's websocket_command decorator attaches the command and extended Probatio schema.
    command = handler._ws_command
    # HA skips schema construction entirely for commands with no arguments.
    schema: dict[Any, Any] = {"type": command} if handler._ws_schema is False else handler._ws_schema.schema
    if schema["type"] != command:
        raise ValueError(f"unexpected command schema for {command}")
    yield f"type {name} struct {{"
    for marker, validator in sorted(schema.items(), key=lambda item: str(item[0])):
        if marker in ("id", "type"):
            continue
        if type(marker) not in (probatio.Required, probatio.Optional):
            raise ValueError(f"{command}: unsupported field marker {marker!r}")
        key = marker.schema
        # Only project the core options this provider manages. Never skip required fields.
        if (
            handler is core.websocket_update_config
            and isinstance(marker, probatio.Optional)
            and key not in {"time_zone", "latitude", "longitude"}
        ):
            continue
        try:
            typ = go_type(validator)
        except ValueError as exc:
            raise ValueError(f"{command}.{key}: {exc}") from exc
        tag = key
        if isinstance(marker, probatio.Optional):
            typ = "*" + typ
            tag += ",omitempty"
        yield f'\t{field_name(key)} {typ} `json:"{tag}"`'
    yield "}"
    yield f"func ({name}) Command() string {{ return {json.dumps(command)} }}"
    yield f"func (r {name}) Message(id int) any {{"
    yield "\treturn struct {"
    yield '\t\tID int `json:"id"`'
    yield '\t\tType string `json:"type"`'
    yield f"\t\t{name}"
    yield "\t}{id, r.Command(), r}"
    yield "}"
    yield ""


def authenticate() -> Iterator[str]:
    # Access-token authentication precedes numbered commands and has its own schema.
    schema = ws_auth.AUTH_MESSAGE_SCHEMA.schema
    token = next(key for key in schema if key == "access_token")
    if not isinstance(token, probatio.Exclusive) or schema[token] is not str:
        raise ValueError("unexpected HA access token schema")
    yield "type Authenticate struct {"
    yield f'\t{field_name(token.schema)} string `json:"{token.schema}"`'
    yield "}"
    yield "func (r Authenticate) Message() any {"
    yield "\treturn struct {"
    yield '\t\tType string `json:"type"`'
    yield "\t\tAuthenticate"
    yield f"\t}}{{{json.dumps(schema['type'])}, r}}"
    yield "}"
    yield ""


def generate() -> Iterator[str]:
    yield "// Code generated by generate.py from Home Assistant WebSocket handlers. DO NOT EDIT."
    yield "package haws"
    yield ""
    yield from authenticate()
    for name, handler in COMMANDS.items():
        yield from request(name, handler)


if __name__ == "__main__":
    Path(sys.argv[1]).write_text("\n".join(generate()))
