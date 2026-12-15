"""config.proto's attribution and policy-service rules hold under protovalidate-py, which checks what cdk8s renders."""

import protovalidate
import pytest
import pytest_bazel

from agentplane.llm_ingress import config_pb2
from agentplane.llm_ingress.models import VerifiedClaim, default_attribution

_IDENTITY = config_pb2.Field(key="identity", source=VerifiedClaim.IDENTITY)
_NAMESPACE = config_pb2.Field(key="namespace", source=VerifiedClaim.NAMESPACE)
_HEADER = config_pb2.JsonHeader(name="x-verified", fields=[_IDENTITY])


@pytest.mark.parametrize(
    "attribution",
    [
        pytest.param(default_attribution(), id="default"),
        pytest.param(config_pb2.Attribution(json_headers=[_HEADER], baggage=[_IDENTITY]), id="both outputs"),
        pytest.param(config_pb2.Attribution(baggage=[_NAMESPACE, _IDENTITY]), id="baggage only"),
    ],
)
def test_attribution_naming_identity_in_every_output(attribution: config_pb2.Attribution) -> None:
    protovalidate.validate(attribution)


@pytest.mark.parametrize(
    "attribution",
    [
        pytest.param(config_pb2.Attribution(), id="no output"),
        pytest.param(
            config_pb2.Attribution(json_headers=[_HEADER], baggage=[_NAMESPACE]), id="baggage without identity"
        ),
        pytest.param(
            config_pb2.Attribution(json_headers=[config_pb2.JsonHeader(name="x-verified", fields=[_NAMESPACE])]),
            id="header without identity",
        ),
    ],
)
def test_attribution_must_name_identity_in_every_output(attribution: config_pb2.Attribution) -> None:
    with pytest.raises(protovalidate.ValidationError):
        protovalidate.validate(attribution)


if __name__ == "__main__":
    pytest_bazel.main()
