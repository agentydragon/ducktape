"""OTLP fixture receiver accepts the protocols used by Agentplane processes."""

import json
from pathlib import Path
from urllib.request import Request, urlopen

import grpc
import pytest_bazel
from opentelemetry.proto.collector.trace.v1 import trace_service_pb2, trace_service_pb2_grpc
from opentelemetry.proto.common.v1.common_pb2 import AnyValue, InstrumentationScope, KeyValue
from opentelemetry.proto.resource.v1.resource_pb2 import Resource
from opentelemetry.proto.trace.v1.trace_pb2 import ResourceSpans, ScopeSpans, Span

from agentplane.system_tests.deployment.process_traces import ProcessTraces


def test_process_spans_are_exported_with_identity_and_parentage(tmp_path: Path) -> None:
    request = trace_service_pb2.ExportTraceServiceRequest(
        resource_spans=[
            ResourceSpans(
                resource=Resource(
                    attributes=[
                        KeyValue(key="service.name", value=AnyValue(string_value="agentplane-environment-runtime")),
                        KeyValue(key="environment.uid", value=AnyValue(string_value="test-environment-uid")),
                    ]
                ),
                scope_spans=[
                    ScopeSpans(
                        scope=InstrumentationScope(name="environment-runtime"),
                        spans=[
                            Span(
                                trace_id=bytes.fromhex("01" * 16),
                                span_id=bytes.fromhex("02" * 8),
                                parent_span_id=bytes.fromhex("03" * 8),
                                name="agentplane.env.runtime.session.create",
                                start_time_unix_nano=100,
                                end_time_unix_nano=200,
                                attributes=[
                                    KeyValue(key="session.id", value=AnyValue(string_value="s1")),
                                    KeyValue(key="agentplane.codex.generation", value=AnyValue(int_value=3)),
                                    KeyValue(key="rpc.grpc.status_code", value=AnyValue(int_value=14)),
                                    KeyValue(key="environment.phase", value=AnyValue(string_value="Quiescing")),
                                    KeyValue(key="runtime.proxy.allow_suspending", value=AnyValue(bool_value=True)),
                                    KeyValue(key="runtime.proxy.pod_ready", value=AnyValue(bool_value=False)),
                                    KeyValue(
                                        key="runtime.proxy.route",
                                        value=AnyValue(string_value="destination_unavailable"),
                                    ),
                                    KeyValue(key="authorization", value=AnyValue(string_value="secret")),
                                ],
                                events=[
                                    Span.Event(
                                        name="agentplane.environment_runtime.quiesce_stage",
                                        time_unix_nano=150,
                                        attributes=[
                                            KeyValue(
                                                key="agentplane.environment_runtime.quiesce.stage",
                                                value=AnyValue(string_value="flushing"),
                                            ),
                                            KeyValue(key="authorization", value=AnyValue(string_value="secret")),
                                        ],
                                    ),
                                    Span.Event(
                                        name="runner.control.ready",
                                        time_unix_nano=160,
                                        attributes=[
                                            KeyValue(
                                                key="environment.incarnation_uid",
                                                value=AnyValue(string_value="test-pod-uid"),
                                            ),
                                            KeyValue(
                                                key="runtime.boot_id", value=AnyValue(string_value="test-boot-id")
                                            ),
                                            KeyValue(key="authorization", value=AnyValue(string_value="secret")),
                                        ],
                                    ),
                                    Span.Event(
                                        name="private.event",
                                        time_unix_nano=175,
                                        attributes=[
                                            KeyValue(
                                                key="agentplane.environment_runtime.quiesce.stage",
                                                value=AnyValue(string_value="quiesced"),
                                            )
                                        ],
                                    ),
                                    Span.Event(
                                        name="agentplane.environment_runtime.quiesce_stage",
                                        time_unix_nano=180,
                                        attributes=[
                                            KeyValue(
                                                key="agentplane.environment_runtime.quiesce.stage",
                                                value=AnyValue(string_value="private-state"),
                                            )
                                        ],
                                    ),
                                    Span.Event(
                                        name="agentplane.gateway.runner.quiesce_stage_observed",
                                        time_unix_nano=190,
                                        attributes=[
                                            KeyValue(
                                                key="agentplane.environment_runtime.quiesce.stage",
                                                value=AnyValue(string_value="quiesced"),
                                            )
                                        ],
                                    ),
                                    Span.Event(
                                        name="agentplane.gateway.runner.quiesce_stage_published",
                                        time_unix_nano=200,
                                        attributes=[
                                            KeyValue(
                                                key="agentplane.environment_runtime.quiesce.stage",
                                                value=AnyValue(string_value="quiesced"),
                                            )
                                        ],
                                    ),
                                ],
                            )
                        ],
                    )
                ],
            )
        ]
    )
    path = tmp_path / "spans.jsonl"
    with ProcessTraces("127.0.0.1", path) as receiver:
        with grpc.insecure_channel(f"127.0.0.1:{receiver.grpc_port}") as channel:
            trace_service_pb2_grpc.TraceServiceStub(channel).Export(request)
        with urlopen(
            Request(
                f"http://127.0.0.1:{receiver.http_port}/v1/traces",
                data=request.SerializeToString(),
                headers={"Content-Type": "application/x-protobuf"},
            )
        ) as response:
            assert response.status == 200
        assert receiver.count == 2

    spans = [json.loads(line) for line in path.read_text().splitlines()]
    assert {span["trace_id"] for span in spans} == {"01" * 16}
    assert {span["parent_span_id"] for span in spans} == {"03" * 8}
    assert {span["service"] for span in spans} == {"agentplane-environment-runtime"}
    assert {span["resource"]["environment.uid"] for span in spans} == {"test-environment-uid"}
    assert {span["attributes"]["session.id"] for span in spans} == {"s1"}
    assert {span["attributes"]["agentplane.codex.generation"] for span in spans} == {3}
    assert {span["attributes"]["rpc.grpc.status_code"] for span in spans} == {14}
    assert {span["attributes"]["environment.phase"] for span in spans} == {"Quiescing"}
    assert all(span["attributes"]["runtime.proxy.allow_suspending"] is True for span in spans)
    assert all(span["attributes"]["runtime.proxy.pod_ready"] is False for span in spans)
    assert {span["attributes"]["runtime.proxy.route"] for span in spans} == {"destination_unavailable"}
    assert all("authorization" not in span["attributes"] for span in spans)
    assert all(
        span["events"]
        == [
            {
                "name": "agentplane.environment_runtime.quiesce_stage",
                "time_unix_nano": 150,
                "attributes": {"agentplane.environment_runtime.quiesce.stage": "flushing"},
            },
            {
                "name": "runner.control.ready",
                "time_unix_nano": 160,
                "attributes": {"environment.incarnation_uid": "test-pod-uid", "runtime.boot_id": "test-boot-id"},
            },
        ]
        for span in spans
    )


if __name__ == "__main__":
    pytest_bazel.main()
