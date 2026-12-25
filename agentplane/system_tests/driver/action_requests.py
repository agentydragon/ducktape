"""Decode Action receipts and decisions from Connect responses."""

from __future__ import annotations

import httpx
import pytest
from google.protobuf import json_format
from google.protobuf.struct_pb2 import Value

from agentplane.action_service.api.contracts import action_service_pb2, operator_action_service_pb2


def action_request(response: httpx.Response) -> action_service_pb2.ActionRequest:
    """Decode an Actions Connect response without rendering identity details on parse failure."""
    __tracebackhide__ = True
    try:
        envelope = action_service_pb2.GetActionRequestResponse()
        json_format.Parse(response.text, envelope)
        if not envelope.HasField("action_request"):
            raise ValueError("Action Service response omitted its request")
        return envelope.action_request
    except json_format.ParseError, ValueError:
        pytest.fail("Connect returned an invalid ActionRequest; response body withheld", pytrace=False)


def decision_response(response: httpx.Response) -> action_service_pb2.ActionRequest:
    """Decode an operator Actions response without rendering identity details on parse failure."""
    __tracebackhide__ = True
    try:
        envelope = operator_action_service_pb2.DecideActionRequestResponse()
        json_format.Parse(response.text, envelope)
        if not envelope.HasField("action_request"):
            raise ValueError("Action Service response omitted its request")
        return envelope.action_request
    except json_format.ParseError, ValueError:
        pytest.fail("Connect returned an invalid decision response; response body withheld", pytrace=False)


def assert_echoed_result(result: Value, message: str) -> None:
    """Check the structured result recorded by the MCP echo tool."""
    result_json = json_format.MessageToDict(result)
    assert isinstance(result_json, dict), result_json
    assert (result_json["content"], result_json.get("isError", False)) == (
        [{"type": "text", "text": f"Echo: {message}"}],
        False,
    )
