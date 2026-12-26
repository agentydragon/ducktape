"""Client-side fold of one EnvironmentService `WatchEnvironments` stream into complete inventories."""

from agentplane.controlplane.environments.api import environment_service_pb2


def _uid(descriptor: environment_service_pb2.EnvironmentDescriptor) -> str:
    if not descriptor.name or not descriptor.uid:
        raise RuntimeError("EnvironmentService returned a descriptor without its name and UID")
    return descriptor.uid


class EnvironmentInventory:
    """One stream's state: opening upserts until `caught_up`, then upserts and removals by UID.

    A reconnected stream opens again, so it needs a new instance.
    """

    def __init__(self) -> None:
        self._complete = False
        self._current: dict[str, environment_service_pb2.EnvironmentDescriptor] = {}

    def apply(
        self, frame: environment_service_pb2.WatchEnvironmentsResponse
    ) -> list[environment_service_pb2.EnvironmentDescriptor] | None:
        """Return the complete inventory, sorted by name, when `frame` changes it."""
        match frame.WhichOneof("frame"):
            case "upsert":
                uid = _uid(frame.upsert)
                if not self._complete and uid in self._current:
                    raise RuntimeError("Environment opening repeated a UID")
                self._current[uid] = frame.upsert
                if not self._complete:
                    return None
            case "caught_up":
                if self._complete:
                    return None
                self._complete = True
            case "removed":
                if not self._complete:
                    raise RuntimeError("Environment removal arrived before caught_up")
                if self._current.pop(frame.removed.uid, None) is None:
                    return None
            case kind:
                raise RuntimeError(f"EnvironmentService returned an unexpected watch frame: {kind=}")
        return sorted(self._current.values(), key=lambda descriptor: (descriptor.name, descriptor.uid))
