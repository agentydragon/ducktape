from contextlib import closing
from http.client import HTTPConnection
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from agentplane.env.native.capture.llm_recording_proxy import (
    _sse_event_name,
    _sse_frames,
    _sse_packet_matches,
    recording_proxy,
)
from testing.threaded_http import serve_http_in_thread


def test_proxy_relays_events_without_capturing_private_headers() -> None:
    frames = [b'data: {"type":"response.created"}\n\n', b'data: {"type":"response.completed"}\n\n']

    class Upstream(BaseHTTPRequestHandler):
        def do_POST(self) -> None:
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Authorization", "private-auth")
            self.send_header("Cookie", "private-cookie")
            self.send_header("Set-Cookie", "private-session")
            self.send_header("X-Trace", "private-trace")
            self.end_headers()
            self.wfile.writelines(frames)

    events: list[dict] = []
    with serve_http_in_thread(ThreadingHTTPServer(("127.0.0.1", 0), Upstream)) as upstream:
        proxy = recording_proxy(
            upstream=f"http://127.0.0.1:{upstream.server_port}", record=lambda event: events.append(event.model_dump())
        )
        with serve_http_in_thread(proxy), closing(HTTPConnection("127.0.0.1", proxy.server_port, timeout=5)) as client:
            client.request("POST", "/responses", body=b"{}", headers={"Authorization": "Bearer private-request"})
            response = client.getresponse()
            assert response.status == 200
            assert response.headers["Content-Type"] == "text/event-stream"
            for header in ("Authorization", "Cookie", "Set-Cookie", "X-Trace"):
                assert header not in response.headers
            assert response.read() == b"".join(frames)

    assert [event["kind"] for event in events] == ["request", "response_chunk", "response_chunk"]
    assert [event["body"].encode() for event in events[1:]] == frames
    assert "private-" not in repr(events)


def test_sse_frames_retain_a_partial_packet_until_its_boundary_arrives() -> None:
    frames, trailing = _sse_frames(b"event: message_start\ndata: {}\n\nevent: content_block_delta\ndata: {")

    assert frames == [b"event: message_start\ndata: {}\n\n"]
    assert _sse_event_name(frames[0]) == "message_start"

    frames, trailing = _sse_frames(trailing + b"}\n\n")

    assert frames == [b"event: content_block_delta\ndata: {}\n\n"]
    assert trailing == b""


def test_sse_event_name_uses_a_responses_data_type_without_an_event_header() -> None:
    assert _sse_event_name(b'data: {"type":"response.created"}\n\n') == "response.created"


def test_sse_packet_matches_a_messages_delta_type() -> None:
    frame = b'event: content_block_delta\ndata: {"type":"content_block_delta","delta":{"type":"text_delta"}}\n\n'

    assert _sse_packet_matches(frame, "text_delta")


if __name__ == "__main__":
    import pytest_bazel

    pytest_bazel.main()
