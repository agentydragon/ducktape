"""Exact direct HistoryService grants for deployment and test settings."""

from collections.abc import Iterable

from agentplane.history_service import config_pb2

_SERVICE = "/agentplane.history_service.HistoryService"
# Add a new RPC here only when these direct callers should receive it.
_READ_METHODS = (
    "BatchGetSessionSummaries",
    "FindSessions",
    "FollowSession",
    "GetSessionSummary",
    "ListSessionTurns",
    "ReadEntityEvidence",
    "ReadEventBodies",
    "ReadNativeFrames",
    "ReadSessionEvents",
    "ReadSessionObservations",
    "ReadSessionViewEntities",
    "WatchSessionSummaries",
)


def service_caller_methods(*, readers: Iterable[str]) -> config_pb2.ServiceCallerMethods:
    return config_pb2.ServiceCallerMethods(
        callers={
            caller: config_pb2.ServiceCallerMethods.Grant(methods=[f"{_SERVICE}/{method}" for method in _READ_METHODS])
            for caller in sorted(readers)
        }
    )
