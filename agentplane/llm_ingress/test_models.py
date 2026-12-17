"""config.proto's attribution and policy-service rules hold under protovalidate-py, which checks what cdk8s renders."""

import protovalidate
import pytest
import pytest_bazel

from agentplane.llm_ingress import config_pb2
from agentplane.llm_ingress.models import default_attribution

_IDENTITY = config_pb2.Field(key="identity", claim=config_pb2.VERIFIED_CLAIM_IDENTITY)
_NAMESPACE = config_pb2.Field(key="namespace", claim=config_pb2.VERIFIED_CLAIM_NAMESPACE)
_HEADER = config_pb2.JsonHeader(name="x-verified", fields=[_IDENTITY])
_SESSION_HEADER = config_pb2.Field(key="x-litellm-session-id", claim=config_pb2.VERIFIED_CLAIM_SESSION_ID)


@pytest.mark.parametrize(
    "attribution",
    [
        pytest.param(default_attribution(), id="default"),
        pytest.param(config_pb2.Attribution(json_headers=[_HEADER], baggage=[_IDENTITY]), id="both outputs"),
        pytest.param(config_pb2.Attribution(baggage=[_NAMESPACE, _IDENTITY]), id="baggage only"),
        pytest.param(
            config_pb2.Attribution(
                json_headers=[_HEADER, config_pb2.JsonHeader(name="X-Other-Verified", fields=[_IDENTITY])]
            ),
            id="distinct headers",
        ),
        pytest.param(config_pb2.Attribution(baggage=[_NAMESPACE]), id="baggage without identity"),
        pytest.param(
            config_pb2.Attribution(json_headers=[config_pb2.JsonHeader(name="x-verified", fields=[_NAMESPACE])]),
            id="JSON header without identity",
        ),
        pytest.param(config_pb2.Attribution(headers=[_SESSION_HEADER]), id="plain header only"),
        pytest.param(
            config_pb2.Attribution(
                baggage=[
                    config_pb2.Field(key="call.step", claim=config_pb2.VERIFIED_CLAIM_STEP_ID),
                    config_pb2.Field(key="call.attempt", claim=config_pb2.VERIFIED_CLAIM_ATTEMPT_ID),
                    config_pb2.Field(key="call.number", claim=config_pb2.VERIFIED_CLAIM_ATTEMPT_NO),
                ]
            ),
            id="provider call sources",
        ),
        pytest.param(
            config_pb2.Attribution(baggage=[_NAMESPACE], strip_headers=["x-litellm-trace-id", "session-id"]),
            id="strip headers",
        ),
    ],
)
def test_valid_attribution(attribution: config_pb2.Attribution) -> None:
    protovalidate.validate(attribution)


@pytest.mark.parametrize(
    "attribution",
    [
        pytest.param(config_pb2.Attribution(), id="no output"),
        pytest.param(
            config_pb2.Attribution(baggage=[_NAMESPACE], strip_headers=["X-Litellm-Trace-Id"]),
            id="strip header not lowercase",
        ),
        pytest.param(
            config_pb2.Attribution(baggage=[_NAMESPACE], strip_headers=["x-a", "x-a"]), id="strip header repeated"
        ),
        pytest.param(
            config_pb2.Attribution(headers=[_SESSION_HEADER], strip_headers=["x-litellm-session-id"]),
            id="strip header named like an output",
        ),
        pytest.param(
            config_pb2.Attribution(baggage=[_NAMESPACE], strip_headers=["content-type"]), id="strip essential header"
        ),
        pytest.param(
            config_pb2.Attribution(
                headers=[config_pb2.Field(key="session-id", claim=config_pb2.VERIFIED_CLAIM_SESSION_ID)]
            ),
            id="plain header without x- prefix",
        ),
        pytest.param(
            config_pb2.Attribution(
                headers=[
                    config_pb2.Field(key="x-litellm-spend-logs-metadata", claim=config_pb2.VERIFIED_CLAIM_SESSION_ID)
                ]
            ),
            id="plain header with a reserved name",
        ),
        pytest.param(config_pb2.Attribution(headers=[_SESSION_HEADER, _SESSION_HEADER]), id="duplicate plain header"),
        pytest.param(
            config_pb2.Attribution(
                json_headers=[config_pb2.JsonHeader(name="x-litellm-session-id", fields=[_IDENTITY])],
                headers=[_SESSION_HEADER],
            ),
            id="plain header named like a JSON header",
        ),
        pytest.param(config_pb2.Attribution(baggage=[_IDENTITY, _IDENTITY]), id="duplicate baggage key"),
        pytest.param(
            config_pb2.Attribution(
                json_headers=[config_pb2.JsonHeader(name="x-verified", fields=[_IDENTITY, _IDENTITY])]
            ),
            id="duplicate header key",
        ),
        pytest.param(
            config_pb2.Attribution(
                baggage=[config_pb2.Field(key="not a token", claim=config_pb2.VERIFIED_CLAIM_IDENTITY)]
            ),
            id="baggage key not a token",
        ),
        pytest.param(
            config_pb2.Attribution(json_headers=[config_pb2.JsonHeader(name="verified", fields=[_IDENTITY])]),
            id="header without x- prefix",
        ),
        pytest.param(
            config_pb2.Attribution(json_headers=[config_pb2.JsonHeader(name="x-bad header", fields=[_IDENTITY])]),
            id="header not a token",
        ),
        pytest.param(
            config_pb2.Attribution(json_headers=[config_pb2.JsonHeader(name="X-Api-Key", fields=[_IDENTITY])]),
            id="credential header",
        ),
        pytest.param(
            config_pb2.Attribution(json_headers=[config_pb2.JsonHeader(name="X-Forwarded-For", fields=[_IDENTITY])]),
            id="routing header",
        ),
    ],
)
def test_invalid_attribution(attribution: config_pb2.Attribution) -> None:
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(attribution)


if __name__ == "__main__":
    pytest_bazel.main()
