"""Compose direct EnvironmentService RPC grants from deployment properties."""

from collections import defaultdict
from collections.abc import Iterable

from agentplane.net.peertls.config import ACTIONS_URI, APP_URI, RUNTIME_PROXY_URI

_SERVICE = "/agentplane.environments.v1.EnvironmentService/"

INVENTORY = (
    "GetEnvironment",
    "GetEnvironmentByName",
    "GetEnvironmentIdentityRecord",
    "GetRuntimeDiagnostics",
    "ListEnvironments",
    "WatchEnvironment",
    "WatchEnvironmentIdentityRecord",
    "WatchEnvironments",
)
VOLUME_ACCESS = ("CreateVolume", "DeleteVolume", "GetVolume", "ListVolumes")
POOL_ACCESS = ("CreateStoragePool", "DeleteStoragePool", "GetStoragePool", "UpdateStoragePool")
SETTINGS_ACCESS = ("SetEnvironmentIdleSuspend", "SetEnvironmentWakeOnSend")


def direct_method_grants(
    *,
    readers: Iterable[str],
    managers: Iterable[str],
    volume_managers: Iterable[str],
    volume_provisioners: Iterable[str],
    direct_creators: Iterable[str],
    deleters: Iterable[str],
    operators: Iterable[str],
    wake_executors: Iterable[str],
    storage_pool_writers: Iterable[str],
    identity_binders: Iterable[str],
    service_actions: bool,
) -> dict[str, list[str]]:
    """Return the sorted, fully qualified EnvironmentService RPCs granted to each caller."""
    grants: dict[str, set[str]] = defaultdict(set)

    def grant(callers: Iterable[str], *methods: str) -> None:
        for caller in callers:
            grants[caller].update(_SERVICE + method for method in methods)

    grant(readers, *INVENTORY)
    grant(
        managers,
        "CreateEnvironment",
        "DeleteEnvironment",
        "SetEnvironmentIdentity",
        "SuspendEnvironment",
        "WatchVolumes",
        "ListStoragePools",
        *SETTINGS_ACCESS,
        *POOL_ACCESS,
        *VOLUME_ACCESS,
    )
    grant(volume_managers, *VOLUME_ACCESS)
    grant(volume_provisioners, "CreateVolume", "GetVolume")
    grant(direct_creators, "CreateEnvironment")
    grant(deleters, "DeleteEnvironment")
    grant(operators, "ResumeEnvironment", "SuspendEnvironment")
    grant(wake_executors, "WakeEnvironment")
    grant(storage_pool_writers, *POOL_ACCESS)
    grant(identity_binders, "SetEnvironmentIdentity")
    grant((APP_URI,), "WatchEnvironmentResources", "WatchEnvironmentResourceSummaries", "WatchRuntimeDiagnostics")
    grant((APP_URI, RUNTIME_PROXY_URI), "WatchRuntimeAssignments")
    if service_actions:
        grant((ACTIONS_URI,), *SETTINGS_ACCESS, "ListStoragePools")
    return {caller: sorted(methods) for caller, methods in sorted(grants.items())}
