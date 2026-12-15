"""Serialize configuration models and source mappings at the ConfigMap text boundary.

Models include their defaults; plain mappings preserve which keys the source supplied.
Protobuf messages are checked against their protovalidate rules and keep only set fields, in field-number order,
under their proto field names.
cdk8s YAML formatting omits null mapping values;
JSON preserves them and uses Pydantic's encoder for model-specific JSON policies.
"""

from __future__ import annotations

from typing import Any

import protovalidate
from cdk8s import Yaml
from google.protobuf.json_format import MessageToDict
from google.protobuf.message import Message
from pydantic import BaseModel, TypeAdapter

_MAPPING = TypeAdapter[dict[str, Any]](dict[str, Any])


def _message_dict(message: Message) -> dict[str, Any]:
    protovalidate.validate(message)
    return MessageToDict(message, preserving_proto_field_name=True)


def yaml_config(data: BaseModel | Message | dict[str, Any], *, exclude_none: bool = False) -> str:
    if isinstance(data, BaseModel):
        rendered = data.model_dump(mode="json", exclude_none=exclude_none)
    elif isinstance(data, Message):
        rendered = _message_dict(data)
    else:
        rendered = _MAPPING.dump_python(data, mode="json", exclude_none=exclude_none)
    return Yaml.format_objects([rendered])


def json_config(data: BaseModel | Message | dict[str, Any]) -> str:
    if isinstance(data, BaseModel):
        rendered = data.model_dump_json(indent=2, ensure_ascii=True)
    elif isinstance(data, Message):
        rendered = _MAPPING.dump_json(_message_dict(data), indent=2, ensure_ascii=True).decode()
    else:
        rendered = _MAPPING.dump_json(data, indent=2, ensure_ascii=True).decode()
    return rendered + "\n"
