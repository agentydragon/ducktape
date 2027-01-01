"""Exact direct service grants used by the Session Dispatcher settings writers."""

from agentplane.controlplane.session_dispatcher import config_pb2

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


def service_caller_methods(*, app: str) -> config_pb2.ServiceCallerMethods:
    """Grant the App its ordinary Dispatcher, admission, and catalog RPCs."""
    grants = config_pb2.ServiceCallerMethods()
    grants.callers[app].methods.extend(f"{_SERVICE}/{method}" for method in (*_GENERAL_METHODS, *_APP_METHODS))
    return grants
