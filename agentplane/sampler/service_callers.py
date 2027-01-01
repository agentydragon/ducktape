"""Exact direct service grants used by Central Sampler settings writers."""

from collections.abc import Iterable

from agentplane.net.peertls.config import SESSIONS_URI
from agentplane.sampler import config_pb2

_HOST_METHODS = (
    "CreateSession",
    "SubmitInput",
    "ChangeModel",
    "ChangeReasoningEffort",
    "InterruptTurn",
    "ListSessions",
    "WatchSessions",
)
_ADMIN_METHODS = ("Compact", "RecoverSession")


def service_caller_methods(admin_callers: Iterable[str] = ()) -> config_pb2.ServiceCallerMethods:
    """Sessions calls HarnessHost; configured admin peers may also Compact and RecoverSession."""
    grants = config_pb2.ServiceCallerMethods()
    grants.callers[SESSIONS_URI].methods.extend(
        f"/agentplane.harness_host.HarnessHost/{method}" for method in _HOST_METHODS
    )
    for caller in admin_callers:
        grants.callers[caller].methods.extend(
            f"/agentplane.sampler_admin.SamplerAdminService/{method}" for method in _ADMIN_METHODS
        )
    return grants
