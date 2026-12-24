"""The History reads a thread window sends through the app's facade, parsed from browser requests."""

from urllib.parse import urlsplit

from playwright.async_api import Request

from agentplane.history_service.api.history import history_service_pb2

# gazelle:include_dep @pypi//protobuf

type WindowRead = (
    history_service_pb2.ListSessionTurnsRequest
    | history_service_pb2.FollowSessionRequest
    | history_service_pb2.ReadSessionEventsRequest
    | history_service_pb2.ReadEventBodiesRequest
)

_UNARY_READS: dict[str, type[WindowRead]] = {
    "ListSessionTurns": history_service_pb2.ListSessionTurnsRequest,
    "ReadSessionEvents": history_service_pb2.ReadSessionEventsRequest,
    "ReadEventBodies": history_service_pb2.ReadEventBodiesRequest,
}


def window_read(request: Request) -> WindowRead | None:
    """The History read a thread window sends in `request`; None for any other request."""
    service, _, procedure = urlsplit(request.url).path.rpartition("/")
    if request.method != "POST" or not service.endswith("/agentplane.history_service.HistoryService"):
        return None
    body = request.post_data_buffer or b""
    if procedure == "FollowSession":
        # A Connect streaming request is enveloped: a flags byte, a 4-byte big-endian length, the message.
        assert body[0] == 0, f"compressed or end-of-stream request envelope: {body[:5]!r}"
        return history_service_pb2.FollowSessionRequest.FromString(body[5 : 5 + int.from_bytes(body[1:5])])
    message = _UNARY_READS.get(procedure)
    return None if message is None else message.FromString(body)


def older_page_bound(request: Request) -> int | None:
    """The cursor a read of the page before the oldest entry held stops below; None for any other request."""
    read = window_read(request)
    if isinstance(read, history_service_pb2.ReadSessionEventsRequest) and read.WhichOneof("select") == "before_cursor":
        return read.before_cursor
    return None
