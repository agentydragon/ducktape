"""Serialize configuration models and source mappings at the ConfigMap text boundary.

Models include their defaults; plain mappings preserve which keys the source supplied.
Protobuf messages are checked against their protovalidate rules and keep only set fields, in field-number order,
under their proto field names; map entries and the keys of `google.protobuf.Struct` objects are sorted, since protobuf
map iteration follows a per-process hash order. A file another source completes at runtime names the top-level fields that source supplies in
`waive_required`; only their `required` rule is waived.
cdk8s YAML formatting omits null mapping values;
JSON preserves them and uses Pydantic's encoder for model-specific JSON policies.
"""

from __future__ import annotations

from collections.abc import Set
from typing import Any

import protovalidate
from cdk8s import Yaml
from google.protobuf.descriptor import FieldDescriptor
from google.protobuf.json_format import MessageToDict
from google.protobuf.message import Message
from pydantic import BaseModel, TypeAdapter

_MAPPING = TypeAdapter[dict[str, Any]](dict[str, Any])


def _message_dict(message: Message, waive_required: Set[str]) -> dict[str, Any]:
    violations = [
        violation
        for violation in protovalidate.collect_violations(message)
        if not (
            violation.proto.rule_id == "required"
            and len(violation.proto.field.elements) == 1
            and violation.proto.field.elements[0].field_name in waive_required
        )
    ]
    if violations:
        # Rule IDs and field paths, never values: a setting can be a credential.
        broken = sorted(
            f"{'.'.join(element.field_name for element in violation.proto.field.elements)}: {violation.proto.rule_id}"
            for violation in violations
        )
        raise protovalidate.ValidationError(f"invalid {message.DESCRIPTOR.full_name}: {'; '.join(broken)}", violations)
    rendered = MessageToDict(message, preserving_proto_field_name=True)
    for field, _ in message.ListFields():
        _sort_maps(field, rendered)
    return rendered


# Arbitrary JSON values: a Struct's fields render in the per-process order of its underlying map.
_JSON_VALUES = frozenset({"google.protobuf.Struct", "google.protobuf.Value", "google.protobuf.ListValue"})


def _sorted_json(value: Any) -> Any:
    if isinstance(value, dict):
        return {key: _sorted_json(value[key]) for key in sorted(value)}
    if isinstance(value, list):
        return [_sorted_json(item) for item in value]
    return value


def _sort_maps(field: FieldDescriptor, rendered: dict[str, Any]) -> None:
    """Sort the map entries and JSON object keys under `field` in a rendered message, recursively."""
    message_type = field.message_type
    if message_type is None or field.name not in rendered:
        return
    if message_type.full_name in _JSON_VALUES:
        rendered[field.name] = _sorted_json(rendered[field.name])
        return
    # Other well-known types render in their own JSON forms, not as their fields.
    if message_type.full_name.startswith("google.protobuf."):
        return
    if message_type.GetOptions().map_entry:
        entries = rendered[field.name] = {key: rendered[field.name][key] for key in sorted(rendered[field.name])}
        message_type = message_type.fields_by_name["value"].message_type
        if message_type is None:
            return
        if message_type.full_name in _JSON_VALUES:
            rendered[field.name] = _sorted_json(entries)
            return
        if message_type.full_name.startswith("google.protobuf."):
            return
        children = list(entries.values())
    elif isinstance(rendered[field.name], list):
        children = rendered[field.name]
    else:
        children = [rendered[field.name]]
    for child in children:
        for nested in message_type.fields:
            _sort_maps(nested, child)


def yaml_config(
    data: BaseModel | Message | dict[str, Any], *, exclude_none: bool = False, waive_required: Set[str] = frozenset()
) -> str:
    if isinstance(data, BaseModel):
        rendered = data.model_dump(mode="json", exclude_none=exclude_none)
    elif isinstance(data, Message):
        rendered = _message_dict(data, waive_required)
    else:
        rendered = _MAPPING.dump_python(data, mode="json", exclude_none=exclude_none)
    return Yaml.format_objects([rendered])


def json_config(data: BaseModel | Message | dict[str, Any], *, waive_required: Set[str] = frozenset()) -> str:
    if isinstance(data, BaseModel):
        rendered = data.model_dump_json(indent=2, ensure_ascii=True)
    elif isinstance(data, Message):
        rendered = _MAPPING.dump_json(_message_dict(data, waive_required), indent=2, ensure_ascii=True).decode()
    else:
        rendered = _MAPPING.dump_json(data, indent=2, ensure_ascii=True).decode()
    return rendered + "\n"
