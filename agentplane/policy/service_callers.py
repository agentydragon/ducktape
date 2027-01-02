"""Exact direct PolicyService record grants used by the settings writers."""

from collections.abc import Iterable

from agentplane.net.peertls.config import (
    CONTROL_PLANE_OBSERVER_URI,
    EGRESS_PROXY_URI,
    ENVIRONMENT_CONTROLLER_URI,
    SESSIONS_URI,
)
from agentplane.policy import config_pb2

_SERVICE = "/agentplane.policy.v1.PolicyService"
# Keep these callers and the egress watch grant below aligned with DirectServiceMethods.Validate
# in internal/rpc/service.go.
_CONDITION_REPORTERS = frozenset((CONTROL_PLANE_OBSERVER_URI, ENVIRONMENT_CONTROLLER_URI, SESSIONS_URI))
_READ_METHODS = (
    "GetIdentity",
    "GetPolicyBinding",
    "GetPolicySet",
    "ListPolicyBindings",
    "ListPolicySetNames",
    "ResolvePolicySetReferences",
)
_WATCH_METHODS = ("WatchIdentities", "WatchPolicyBindings", "WatchPolicySets")
_WRITE_METHODS = ("CreateIdentity", "DeleteIdentity", "GrantIdentityPolicyBinding", "RevokeIdentityPolicyBinding")
_MANAGE_METHODS = (
    "CreateEgressCredential",
    "CreatePolicyBinding",
    "CreatePolicySet",
    "DeleteEgressCredential",
    "DeletePolicyBinding",
    "DeletePolicySet",
    "GetEgressCredential",
    "UpdateEgressCredential",
    "UpdatePolicyBinding",
    "UpdatePolicySet",
)


def service_caller_methods(
    *,
    readers: Iterable[str],
    writers: Iterable[str],
    managers: Iterable[str],
    identity_readers: Iterable[str] = (),
    identity_reference_readers: Iterable[str] = (),
    watch_only_readers: Iterable[str] = (),
) -> config_pb2.ServiceCallerMethods:
    """Render only record grants; workload and claim authorization use separate settings."""
    grants = config_pb2.ServiceCallerMethods()
    for caller in sorted(readers):
        methods = grants.callers[caller].methods
        methods.extend(f"{_SERVICE}/{method}" for method in (*_READ_METHODS, *_WATCH_METHODS))
        if caller == EGRESS_PROXY_URI:
            methods.append(f"{_SERVICE}/WatchEgressCredentials")
        if caller in _CONDITION_REPORTERS:
            methods.append(f"{_SERVICE}/ReportPolicyBindingCondition")
    for caller in sorted(watch_only_readers):
        grants.callers[caller].methods.extend(f"{_SERVICE}/{method}" for method in _WATCH_METHODS)
    for caller in sorted(identity_readers):
        grants.callers[caller].methods.extend(f"{_SERVICE}/{method}" for method in ("GetIdentity", "WatchIdentities"))
    for caller in sorted(identity_reference_readers):
        grants.callers[caller].methods.append(f"{_SERVICE}/ResolveIdentityReference")
    for caller in sorted(writers):
        grants.callers[caller].methods.extend(f"{_SERVICE}/{method}" for method in _WRITE_METHODS)
    for caller in sorted(managers):
        grants.callers[caller].methods.extend(f"{_SERVICE}/{method}" for method in _MANAGE_METHODS)
    return grants
