"""Serialize configuration models and source mappings at the ConfigMap text boundary.

Models include their defaults; plain mappings preserve which keys the source supplied.
Protobuf messages are checked against their protovalidate rules and keep only set fields, in field-number order,
under their proto field names, with 64-bit integers as JSON numbers in JSON; map entries and the keys of
`google.protobuf.Struct` objects are sorted, since protobuf map iteration follows a per-process hash order. A file
another source completes at runtime names the top-level fields that source supplies in
`waive_required`; only their `required` rule is waived.
cdk8s YAML formatting omits null mapping values;
JSON preserves them and uses Pydantic's encoder for model-specific JSON policies.
"""

from __future__ import annotations

from collections.abc import Iterable, Set
from typing import Any

import protovalidate
from cdk8s import Yaml
from google.protobuf.descriptor import FieldDescriptor
from google.protobuf.json_format import MessageToDict
from google.protobuf.message import Message
from pydantic import BaseModel, TypeAdapter

_MAPPING = TypeAdapter[dict[str, Any]](dict[str, Any])


def _field_names(violation: protovalidate.Violation) -> list[str]:
    # A message-level rule's violation has no field path.
    path = violation.proto.field
    return [] if path is None else [element.field_name for element in path.elements]


def _waived(violation: protovalidate.Violation, waive_required: Set[str]) -> bool:
    names = _field_names(violation)
    return violation.proto.rule_id == "required" and len(names) == 1 and names[0] in waive_required


def _message_dict(message: Message, waive_required: Set[str], *, int64_numbers: bool) -> dict[str, Any]:
    violations = [
        violation for violation in protovalidate.collect_violations(message) if not _waived(violation, waive_required)
    ]
    if violations:
        # Rule IDs and field paths, never values: a setting can be a credential.
        broken = sorted(f"{'.'.join(_field_names(violation))}: {violation.proto.rule_id}" for violation in violations)
        raise protovalidate.ValidationError(f"invalid {message.DESCRIPTOR.full_name}: {'; '.join(broken)}", violations)
    rendered = MessageToDict(message, preserving_proto_field_name=True)
    return _message([field for field, _ in message.ListFields()], rendered, int64_numbers)


_INT64_TYPES = frozenset(
    {
        FieldDescriptor.TYPE_INT64,
        FieldDescriptor.TYPE_UINT64,
        FieldDescriptor.TYPE_SINT64,
        FieldDescriptor.TYPE_FIXED64,
        FieldDescriptor.TYPE_SFIXED64,
    }
)
_JSON_VALUE_TYPES = frozenset({"google.protobuf.Value", "google.protobuf.ListValue", "google.protobuf.Struct"})


def _message(fields: Iterable[FieldDescriptor], rendered: dict[str, Any], int64_numbers: bool) -> dict[str, Any]:
    """Sort map entries and spell numbers as plain numbers in a rendered message, recursively.

    `MessageToDict` writes a `Value`'s integral double as a float, and proto3 JSON quotes 64-bit integers. Protobuf
    readers accept plain numbers for both, as do readers that predate a file's schema. `int64_numbers` unquotes the
    64-bit integers; cdk8s YAML formats through JavaScript numbers, which can't hold every one."""
    for field in fields:
        if field.name in rendered:
            rendered[field.name] = _field(field, rendered[field.name], int64_numbers)
    return rendered


def _field(field: FieldDescriptor, rendered: Any, int64_numbers: bool) -> Any:
    if field.message_type is not None and field.message_type.GetOptions().map_entry:
        value_field = field.message_type.fields_by_name["value"]
        return {key: _element(value_field, rendered[key], int64_numbers) for key in sorted(rendered)}
    if field.is_repeated:
        return [_element(field, item, int64_numbers) for item in rendered]
    return _element(field, rendered, int64_numbers)


def _element(field: FieldDescriptor, rendered: Any, int64_numbers: bool) -> Any:
    message_type = field.message_type
    if message_type is None:
        return int(rendered) if int64_numbers and field.type in _INT64_TYPES else rendered
    if message_type.full_name in _JSON_VALUE_TYPES:
        return _json_value(rendered)
    # Other well-known types render in their own JSON forms, not as their fields.
    if message_type.full_name.startswith("google.protobuf."):
        return rendered
    return _message(message_type.fields, rendered, int64_numbers)


def _json_value(rendered: Any) -> Any:
    """Sort object keys, whose order follows a `Struct`'s per-process map order, and write integral numbers as ints."""
    if isinstance(rendered, float) and rendered.is_integer():
        return int(rendered)
    if isinstance(rendered, list):
        return [_json_value(item) for item in rendered]
    if isinstance(rendered, dict):
        return {key: _json_value(rendered[key]) for key in sorted(rendered)}
    return rendered


def yaml_config(
    data: BaseModel | Message | dict[str, Any], *, exclude_none: bool = False, waive_required: Set[str] = frozenset()
) -> str:
    if isinstance(data, BaseModel):
        rendered = data.model_dump(mode="json", exclude_none=exclude_none)
    elif isinstance(data, Message):
        rendered = _message_dict(data, waive_required, int64_numbers=False)
    else:
        rendered = _MAPPING.dump_python(data, mode="json", exclude_none=exclude_none)
    return Yaml.format_objects([rendered])


def compact_json_config(message: Message) -> str:
    """Compact UTF-8 JSON, for files whose existing bytes were rendered that way."""
    return _MAPPING.dump_json(_message_dict(message, frozenset(), int64_numbers=True)).decode()


def json_config(data: BaseModel | Message | dict[str, Any], *, waive_required: Set[str] = frozenset()) -> str:
    if isinstance(data, BaseModel):
        rendered = data.model_dump_json(indent=2, ensure_ascii=True)
    elif isinstance(data, Message):
        rendered = _MAPPING.dump_json(
            _message_dict(data, waive_required, int64_numbers=True), indent=2, ensure_ascii=True
        ).decode()
    else:
        rendered = _MAPPING.dump_json(data, indent=2, ensure_ascii=True).decode()
    return rendered + "\n"
