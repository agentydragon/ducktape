"""Exact direct service grants used by the Session Dispatcher settings writers."""

from collections.abc import Iterable

from agentplane.controlplane.session_dispatcher import config_pb2
from agentplane.net.peertls.config import APP_URI

_SERVICE = "/agentplane.runner_gateway.dispatcher.SessionDispatcherService"
_GENERAL_METHODS = (
    "AcknowledgeMailbox",
    "AppendMailboxEvent",
    "AppendMailboxMessage",
    "AttachSession",
    "BatchGetDispatches",
    "CancelDispatch",
    "CancelSubscription",
    "ChangeModel",
    "ChangeReasoningEffort",
    "CreateSession",
    "CreateSubscription",
    "FollowMailbox",
    "GetDispatch",
    "GetMailboxMessage",
    "GetMailboxStatus",
    "GetSession",
    "GetSubscription",
    "InterruptTurn",
    "ListSessionDispatches",
    "ListSessions",
    "ListSubscriptions",
    "ReadMailbox",
    "RenewSubscription",
    "SubmitInput",
    "WatchDispatches",
    "WatchMailboxStatus",
    "WatchSessions",
    "WatchSubscriptions",
)
_APP_METHODS = (
    "ArchiveHistoricalSession",
    "ArchiveSession",
    "CloseSession",
    "ReopenSession",
    "SetupThreadSubscription",
    "UnarchiveHistoricalSession",
    "UnarchiveSession",
    "WatchHistoricalSessions",
)


def service_caller_methods(general_callers: Iterable[str]) -> config_pb2.ServiceCallerMethods:
    """Give the App admission and catalog RPCs alongside the ordinary Dispatcher grants."""
    grants = config_pb2.ServiceCallerMethods()
    for caller in general_callers:
        grants.callers[caller].methods.extend(f"{_SERVICE}/{method}" for method in _GENERAL_METHODS)
    grants.callers[APP_URI].methods.extend(f"{_SERVICE}/{method}" for method in _APP_METHODS)
    return grants
