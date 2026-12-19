"""config.proto's enum-comparing CEL rules hold under protovalidate-py, which checks the settings cdk8s renders.

Each rule accepts the old string form and the new enum form, whether the Model is validated alone or as a
`Settings.models` value.
"""

from collections.abc import Callable

import protovalidate
import pytest
import pytest_bazel
from google.protobuf.message import Message

from agentplane.sampler import config_pb2

_RULES = frozenset({"model.json_exec_encoding", "model.auto_compact_tokens", "settings.context_group_shape"})

type Placement = Callable[[config_pb2.Model], Message]


def _alone(model: config_pb2.Model) -> Message:
    return model


def _in_settings(model: config_pb2.Model) -> Message:
    settings = config_pb2.Settings()
    settings.models["test-route"].CopyFrom(model)
    return settings


def _broken(message: Message) -> set[str]:
    # Settings' unrelated required fields are left unset; only the rules under test matter here.
    return {violation.proto.rule_id for violation in protovalidate.collect_violations(message)} & _RULES


_LITE = config_pb2.Responses(api_dialect=config_pb2.RESPONSES_DIALECT_LITE)
_STANDARD = config_pb2.Responses(api_dialect=config_pb2.RESPONSES_DIALECT_STANDARD)
_OLD_LITE = config_pb2.Responses(dialect="lite")
_OLD_STANDARD = config_pb2.Responses(dialect="standard")


def _chat(encoding: config_pb2.Model) -> config_pb2.Model:
    model = config_pb2.Model(connection="test-connection", provider_model="test-model", api="chat_completions")
    model.MergeFrom(encoding)
    return model


def _responses(responses: config_pb2.Responses, *, auto_compact_tokens: int | None = None) -> config_pb2.Model:
    return config_pb2.Model(
        connection="test-connection",
        provider_model="test-model",
        api="responses",
        exec_tool_encoding=config_pb2.EXEC_ENCODING_FREEFORM,
        auto_compact_tokens=auto_compact_tokens,
        responses=responses,
    )


@pytest.mark.parametrize("place", [_alone, _in_settings])
@pytest.mark.parametrize(
    ("model", "broken"),
    [
        (_chat(config_pb2.Model(exec_tool_encoding=config_pb2.EXEC_ENCODING_JSON)), set()),
        (_chat(config_pb2.Model(exec_tool_encoding=config_pb2.EXEC_ENCODING_FREEFORM)), {"model.json_exec_encoding"}),
        (_chat(config_pb2.Model(exec_encoding="json")), set()),
        (_chat(config_pb2.Model(exec_encoding="freeform")), {"model.json_exec_encoding"}),
        (_responses(_LITE, auto_compact_tokens=5), set()),
        (_responses(_STANDARD, auto_compact_tokens=5), {"model.auto_compact_tokens"}),
        (_responses(_OLD_LITE, auto_compact_tokens=5), set()),
        (_responses(_OLD_STANDARD, auto_compact_tokens=5), {"model.auto_compact_tokens"}),
        (_responses(_STANDARD), set()),
    ],
)
def test_model_rules(place: Placement, model: config_pb2.Model, broken: set[str]) -> None:
    assert _broken(place(model)) == broken


@pytest.mark.parametrize(
    ("first", "second", "broken"),
    [
        (_LITE, _LITE, set()),
        (_LITE, _OLD_LITE, set()),
        (_STANDARD, _OLD_STANDARD, set()),
        (_LITE, _STANDARD, {"settings.context_group_shape"}),
        (_OLD_LITE, _STANDARD, {"settings.context_group_shape"}),
        (_OLD_LITE, _OLD_STANDARD, {"settings.context_group_shape"}),
    ],
)
def test_context_group_routes_share_a_dialect(
    first: config_pb2.Responses, second: config_pb2.Responses, broken: set[str]
) -> None:
    settings = config_pb2.Settings()
    for route, responses in (("first-route", first), ("second-route", second)):
        settings.models[route].CopyFrom(_responses(responses))
    settings.context_compatibility_route_groups["test-group"].routes.extend(["first-route", "second-route"])
    assert _broken(settings) == broken


if __name__ == "__main__":
    pytest_bazel.main()
