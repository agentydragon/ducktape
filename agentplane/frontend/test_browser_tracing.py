"""Exercise the production Agentplane bundle's browser tracing end to end."""

import os
from pathlib import Path
from urllib.parse import urlsplit

import pytest_bazel
from opentelemetry.proto.collector.trace.v1.trace_service_pb2 import ExportTraceServiceRequest
from playwright.async_api import ConsoleMessage, Page, Request, Route
from python.runfiles import Runfiles

# gazelle:include_dep //util:playwright

pytest_plugins = ("util.playwright",)

ORIGIN = "https://agentplane.test:9443"
SESSION_PATH = "/upstream/app/agentplane.app.AppService/CreateSession"
SAME_ORIGIN = ORIGIN + SESSION_PATH + "?private=synthetic-private-value"
CROSS_ORIGIN = "https://unrelated.test/trace-probe"
TRACE_ENDPOINT = ORIGIN + "/telemetry/v1/traces"
SPAN_NAME = f"POST {SESSION_PATH}"


def _trace_payload(request: Request) -> ExportTraceServiceRequest:
    payload = ExportTraceServiceRequest()
    payload.ParseFromString(request.post_data_buffer or b"")
    return payload


def _has_probe_span(request: Request) -> bool:
    return (
        request.url == TRACE_ENDPOINT
        and request.method == "POST"
        and any(
            span.name == SPAN_NAME
            for resource in _trace_payload(request).resource_spans
            for scope in resource.scope_spans
            for span in scope.spans
        )
    )


async def test_browser_tracing_export_and_headers(page: Page) -> None:
    location = Runfiles.CreateOrRaise().Rlocation(os.environ["AGENTPLANE_BUNDLE"])
    assert location is not None
    bundle = Path(location)
    errors: list[str] = []

    def record_initialization_error(message: ConsoleMessage) -> None:
        if "Failed to initialize browser tracing" in message.text:
            errors.append(message.text)

    async def serve(route: Route) -> None:
        url = route.request.url
        if url == TRACE_ENDPOINT:
            await route.fulfill(body=b"", content_type="application/x-protobuf")
        elif url == CROSS_ORIGIN:
            await route.fulfill(headers={"access-control-allow-origin": ORIGIN}, json={})
        elif url == SAME_ORIGIN:
            await route.fulfill(json={})
        else:
            asset_path = urlsplit(url).path.removeprefix("/") or "index.html"
            asset = bundle / asset_path
            if url.startswith(ORIGIN + "/") and asset.is_file():
                await route.fulfill(path=asset)
            else:
                await route.fulfill(status=404, json={})

    await page.route("**/*", serve)
    page.on("console", record_initialization_error)
    await page.goto(ORIGIN)
    await page.locator("#root > *").first.wait_for(state="attached")
    assert not errors

    async with page.expect_request(_has_probe_span, timeout=20_000) as export:
        async with page.expect_request(lambda request: request.url == SAME_ORIGIN) as same_origin:
            await page.evaluate(
                "(url) => fetch(new Request(url, { method: 'POST', body: 'synthetic-environment-uid' }))", SAME_ORIGIN
            )
        async with page.expect_request(lambda request: request.url == CROSS_ORIGIN) as cross_origin:
            await page.evaluate("(url) => fetch(url)", CROSS_ORIGIN)

    same_headers = await (await same_origin.value).all_headers()
    cross_headers = await (await cross_origin.value).all_headers()
    assert "traceparent" not in cross_headers
    _, trace_id, span_id, _ = same_headers["traceparent"].split("-")

    request = await export.value
    assert request.headers["content-type"] == "application/x-protobuf"
    body = request.post_data_buffer
    assert body is not None
    assert b"synthetic-environment-uid" not in body
    assert b"synthetic-private-value" not in body
    for resource in _trace_payload(request).resource_spans:
        resource_attributes = {item.key: item.value.string_value for item in resource.resource.attributes}
        for scope in resource.scope_spans:
            for span in scope.spans:
                if span.name != SPAN_NAME:
                    continue
                assert resource_attributes["service.name"] == "agentplane-web"
                assert span.trace_id.hex() == trace_id
                assert span.span_id.hex() == span_id
                attributes = {item.key: item.value for item in span.attributes}
                assert attributes["url.full"].string_value == SESSION_PATH
                assert attributes["server.address"].string_value == ""
                assert attributes["server.port"].int_value == 0
                return
    raise AssertionError("Probe span not found in OTLP payload")


if __name__ == "__main__":
    pytest_bazel.main()
