"""The WatchEnvironments fold yields complete inventories and ignores removals of unknown UIDs."""

import pytest
import pytest_bazel
from google.protobuf.empty_pb2 import Empty

from agentplane.controlplane.environments.testing.environment_inventory import EnvironmentInventory
from agentplane.controlplane.environments.v1 import environment_service_pb2


def _descriptor(name: str, uid: str) -> environment_service_pb2.EnvironmentDescriptor:
    return environment_service_pb2.EnvironmentDescriptor(name=name, uid=uid)


def _removed(uid: str) -> environment_service_pb2.WatchEnvironmentsResponse:
    return environment_service_pb2.WatchEnvironmentsResponse(
        removed=environment_service_pb2.EnvironmentRemoval(uid=uid)
    )


def _upsert(
    descriptor: environment_service_pb2.EnvironmentDescriptor,
) -> environment_service_pb2.WatchEnvironmentsResponse:
    return environment_service_pb2.WatchEnvironmentsResponse(upsert=descriptor)


_CAUGHT_UP = environment_service_pb2.WatchEnvironmentsResponse(caught_up=Empty())


def test_inventory_opens_from_upserts_then_applies_changes() -> None:
    inventory = EnvironmentInventory()
    second, first = _descriptor("second", "second-uid"), _descriptor("first", "first-uid")
    replacement = _descriptor("first", "replacement-uid")

    assert inventory.apply(_upsert(second)) is None
    assert inventory.apply(_upsert(first)) is None
    assert inventory.apply(_CAUGHT_UP) == [first, second]
    assert inventory.apply(_removed("first-uid")) == [second]
    assert inventory.apply(_removed("first-uid")) is None
    assert inventory.apply(_CAUGHT_UP) is None
    assert inventory.apply(_upsert(replacement)) == [replacement, second]
    assert inventory.apply(_removed("replacement-uid")) == [second]


_EARLY = _descriptor("early", "early-uid")


@pytest.mark.parametrize(
    ("opening", "frame", "reason"),
    [
        ([], _removed("early-uid"), "before caught_up"),
        ([_upsert(_EARLY)], _upsert(_EARLY), "repeated a UID"),
        (
            [],
            environment_service_pb2.WatchEnvironmentsResponse(
                snapshot=environment_service_pb2.EnvironmentChunk(environments=[_EARLY])
            ),
            "unexpected watch frame",
        ),
    ],
)
def test_malformed_openings_are_rejected(
    opening: list[environment_service_pb2.WatchEnvironmentsResponse],
    frame: environment_service_pb2.WatchEnvironmentsResponse,
    reason: str,
) -> None:
    inventory = EnvironmentInventory()
    for earlier in opening:
        assert inventory.apply(earlier) is None
    with pytest.raises(RuntimeError, match=reason):
        inventory.apply(frame)


if __name__ == "__main__":
    pytest_bazel.main()
