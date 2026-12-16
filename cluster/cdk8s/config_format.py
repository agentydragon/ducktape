"""Serialize configuration models and source mappings at the ConfigMap text boundary.

Models include their defaults; plain mappings preserve which keys the source supplied.
Protobuf messages are checked against their protovalidate rules and keep only set fields, in field-number order,
under their proto field names, with map entries sorted by key. A file another source completes at runtime names the
top-level fields that source supplies in `waive_required`; only their `required` rule is waived.
cdk8s YAML formatting omits null mapping values;
JSON preserves them and uses Pydantic's encoder for model-specific JSON policies.
"""

from __future__ import annotations

from collections.abc import Set
from typing import Any, TypeIs, cast

import protovalidate
from cdk8s import Yaml
from google.protobuf.descriptor import Descriptor
from google.protobuf.json_format import MessageToDict
from google.protobuf.message import Message
from pydantic import BaseModel, TypeAdapter

_MAPPING = TypeAdapter[dict[str, Any]](dict[str, Any])


def _own_message(field_type: Descriptor | None) -> TypeIs[Descriptor]:
    """Well-known types (ListValue, Struct, ...) render as JSON values, not field mappings."""
    return field_type is not None and not field_type.full_name.startswith("google.protobuf.")


def _sorted_maps(descriptor: Descriptor, rendered: dict[str, Any]) -> dict[str, Any]:
    """Python's protobuf iterates maps in a per-process order; sorting keeps the rendered file reproducible."""
    for field in descriptor.fields:
        if field.name not in rendered or not _own_message(field.message_type):
            continue
        value = rendered[field.name]
        if field.message_type.GetOptions().map_entry:
            entry = field.message_type.fields_by_name["value"].message_type
            rendered[field.name] = {
                key: _sorted_maps(entry, item) if _own_message(entry) else item for key, item in sorted(value.items())
            }
        elif isinstance(value, list):
            rendered[field.name] = [_sorted_maps(field.message_type, item) for item in value]
        else:
            rendered[field.name] = _sorted_maps(field.message_type, value)
    return rendered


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
        raise protovalidate.ValidationError(f"invalid {message.DESCRIPTOR.full_name}", violations)
    # The stubs type DESCRIPTOR as the public Descriptor or upb's; at runtime upb's is the public one.
    descriptor = cast(Descriptor, message.DESCRIPTOR)
    return _sorted_maps(descriptor, MessageToDict(message, preserving_proto_field_name=True))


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
