"""Client-side fold of one EnvironmentService `WatchEnvironments` stream into complete inventories."""

from agentplane.controlplane.environments.v1 import environment_service_pb2


def _uid(descriptor: environment_service_pb2.EnvironmentDescriptor) -> str:
    if not descriptor.name or not descriptor.uid:
        raise RuntimeError("EnvironmentService returned a descriptor without its name and UID")
    return descriptor.uid


class EnvironmentInventory:
    """One stream's state: snapshot chunks until completion, then upserts and removals by UID.

    A reconnected stream starts over with a fresh snapshot, so it needs a new instance.
    """

    def __init__(self) -> None:
        self._pending: dict[str, environment_service_pb2.EnvironmentDescriptor] | None = {}
        self._current: dict[str, environment_service_pb2.EnvironmentDescriptor] = {}

    def apply(
        self, frame: environment_service_pb2.WatchEnvironmentsResponse
    ) -> list[environment_service_pb2.EnvironmentDescriptor] | None:
        """Return the complete inventory, sorted by name, when `frame` changes it."""
        match frame.WhichOneof("frame"):
            case "snapshot":
                if self._pending is None:
                    raise RuntimeError("unexpected Environment snapshot chunk")
                for descriptor in frame.snapshot.environments:
                    self._pending[_uid(descriptor)] = descriptor
                return None
            case "snapshot_complete":
                if self._pending is None:
                    raise RuntimeError("unexpected Environment snapshot completion")
                self._current, self._pending = self._pending, None
            case "upsert":
                if self._pending is not None:
                    raise RuntimeError("Environment update arrived before snapshot completion")
                self._current[_uid(frame.upsert)] = frame.upsert
            case "removed":
                if self._pending is not None:
                    raise RuntimeError("Environment removal arrived before snapshot completion")
                if self._current.pop(frame.removed.uid, None) is None:
                    return None
            case _:
                raise RuntimeError("EnvironmentService returned an empty watch frame")
        return sorted(self._current.values(), key=lambda descriptor: (descriptor.name, descriptor.uid))
