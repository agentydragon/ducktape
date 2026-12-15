"""Lifecycle tests for durable provider import ownership."""

from __future__ import annotations

import asyncio
from contextlib import asynccontextmanager
from types import SimpleNamespace

import pytest
import pytest_bazel
from filelock import Timeout

from platform_sessions.provider import provider_runtime
from platform_sessions.provider.instance_ownership import InstanceOwnership
from platform_sessions.provider.provider_runtime import create_provider_control_service, provider_control_lifespan


class _Service:
    def __init__(self, events: list[str]):
        self.events = events
        self.shutdown_results = iter((False, True))

    async def drain(self):
        self.events.append("drain")
        return next(self.shutdown_results)

    async def close(self):
        self.events.append("ownership close")


class _BlockedService:
    def __init__(self, events: list[str], entered: asyncio.Event, release: asyncio.Event):
        self.events = events
        self.entered = entered
        self.release = release

    async def drain(self):
        self.events.append("drain entered")
        self.entered.set()
        await self.release.wait()
        self.events.append("drain complete")
        return True

    async def close(self):
        self.events.append("ownership close")


class _ClosingService:
    def __init__(self, events: list[str], ownership: dict[str, InstanceOwnership]):
        self.events = events
        self.ownership = ownership

    async def drain(self):
        self.events.append("drain")
        return True

    async def close(self):
        self.events.append("ownership close")
        for owner in self.ownership.values():
            owner.close()


class _Control:
    def __init__(self, events: list[str]):
        self.events = events

    async def start(self):
        self.events.append("control start")

    async def stop(self):
        self.events.append("control stop")


@asynccontextmanager
async def _owner_lifespan(events: list[str]):
    events.append("owner start")
    try:
        yield
    finally:
        events.append("owner stop")


async def test_control_and_owner_remain_open_until_import_drain_completes():
    events: list[str] = []
    service = _Service(events)
    control = _Control(events)

    async with provider_control_lifespan(_owner_lifespan(events), lambda: service, control, lambda _: None):
        events.append("serving")

    assert events == [
        "owner start",
        "control start",
        "serving",
        "drain",
        "drain",
        "control stop",
        "owner stop",
        "ownership close",
    ]


async def test_cancellation_does_not_release_owner_or_listener_before_drain():
    events: list[str] = []
    entered = asyncio.Event()
    release = asyncio.Event()
    service = _BlockedService(events, entered, release)
    control = _Control(events)

    async def run_lifespan():
        async with provider_control_lifespan(_owner_lifespan(events), lambda: service, control, lambda _: None):
            events.append("serving")

    task = asyncio.create_task(run_lifespan())
    await entered.wait()
    task.cancel()
    await asyncio.sleep(0)
    assert "owner stop" not in events
    assert "control stop" not in events

    release.set()
    with pytest.raises(asyncio.CancelledError):
        await task

    assert events[-4:] == ["drain complete", "control stop", "owner stop", "ownership close"]


async def test_ownership_acquisition_failure_releases_earlier_locks_before_owner_start(tmp_path):
    first = SimpleNamespace(id="first", state_dir=tmp_path / "first")
    second = SimpleNamespace(id="second", state_dir=tmp_path / "second")
    held_ownership = InstanceOwnership(second.state_dir / "imports")
    events: list[str] = []
    control = _Control(events)

    # Keep the traceback alive so garbage collection cannot release the first lock for us.
    with pytest.raises(Timeout) as _failure:
        async with provider_control_lifespan(
            _owner_lifespan(events),
            lambda: create_provider_control_service(object(), [first, second]),
            control,
            lambda _: None,
        ):
            pytest.fail("owner must not start while another process holds an instance lock")

    assert events == []
    assert (first.state_dir / "imports").is_dir()
    InstanceOwnership(first.state_dir / "imports").close()
    held_ownership.close()


@pytest.fixture
def owned_service(tmp_path, monkeypatch):
    """Exercise the real acquisition path with a service that records shutdown order."""
    monkeypatch.setattr(
        provider_runtime, "SessionProviderControlService", lambda _backend, ownership: _ClosingService([], ownership)
    )
    return create_provider_control_service(object(), [SimpleNamespace(id="member", state_dir=tmp_path)])


async def test_service_slot_failure_drains_and_releases_ownership(tmp_path, owned_service):
    events = owned_service.events

    def unavailable(_service):
        raise RuntimeError("service slot unavailable")

    with pytest.raises(RuntimeError, match="service slot unavailable"):
        async with provider_control_lifespan(
            _owner_lifespan(events), lambda: owned_service, _Control(events), unavailable
        ):
            pytest.fail("service-slot failure must happen before owner startup")

    assert events == ["drain", "ownership close"]
    InstanceOwnership(tmp_path / "imports").close()


async def test_body_failure_still_releases_after_successful_owner_exit(tmp_path, owned_service):
    events = owned_service.events
    control = _Control(events)

    with pytest.raises(ValueError, match="synthetic body failure"):
        async with provider_control_lifespan(_owner_lifespan(events), lambda: owned_service, control, lambda _: None):
            raise ValueError("synthetic body failure")

    assert events == ["owner start", "control start", "drain", "control stop", "owner stop", "ownership close"]
    InstanceOwnership(tmp_path / "imports").close()


@pytest.mark.parametrize("failure", [RuntimeError, asyncio.CancelledError])
async def test_listener_shutdown_failure_retains_ownership(tmp_path, owned_service, failure):
    class FailingStopControl(_Control):
        async def stop(self):
            self.events.append("control stop failed")
            raise failure("synthetic listener shutdown failure")

    events = owned_service.events

    with pytest.raises(failure, match="listener shutdown failure"):
        async with provider_control_lifespan(
            _owner_lifespan(events), lambda: owned_service, FailingStopControl(events), lambda _: None
        ):
            pass

    with pytest.raises(Timeout):
        InstanceOwnership(tmp_path / "imports")
    assert events == ["owner start", "control start", "drain", "control stop failed", "owner stop"]
    await owned_service.close()
    InstanceOwnership(tmp_path / "imports").close()


async def test_ownership_is_not_released_until_provider_owner_exits(tmp_path, owned_service):
    events = owned_service.events
    control = _Control(events)

    @asynccontextmanager
    async def owner_lifespan():
        events.append("owner start")
        try:
            yield
        finally:
            with pytest.raises(Timeout):
                InstanceOwnership(tmp_path / "imports")
            events.append("owner stop")

    async with provider_control_lifespan(owner_lifespan(), lambda: owned_service, control, lambda _: None):
        events.append("serving")

    assert events == [
        "owner start",
        "control start",
        "serving",
        "drain",
        "control stop",
        "owner stop",
        "ownership close",
    ]
    InstanceOwnership(tmp_path / "imports").close()


@pytest.mark.parametrize("phase", ["startup", "shutdown"])
async def test_failed_provider_owner_retains_ownership_until_process_exit(tmp_path, owned_service, phase):
    events = owned_service.events

    @asynccontextmanager
    async def failing_owner():
        events.append("owner start")
        if phase == "startup":
            raise RuntimeError("synthetic owner startup failure")
        yield
        events.append("owner stop failed")
        raise RuntimeError("synthetic owner shutdown failure")

    with pytest.raises(RuntimeError, match=f"owner {phase} failure"):
        async with provider_control_lifespan(failing_owner(), lambda: owned_service, _Control(events), lambda _: None):
            events.append("serving")

    if phase == "startup":
        assert events == ["owner start", "drain"]
    else:
        assert events == ["owner start", "control start", "serving", "drain", "control stop", "owner stop failed"]
    with pytest.raises(Timeout):
        InstanceOwnership(tmp_path / "imports")

    await owned_service.close()
    InstanceOwnership(tmp_path / "imports").close()


def test_service_constructor_failure_releases_instance_ownership(tmp_path, monkeypatch):
    state_dir = tmp_path / "instance-state"
    instance = SimpleNamespace(id="member", state_dir=state_dir)

    def fail_constructor(_backend, ownership):
        assert set(ownership) == {"member"}
        with pytest.raises(Timeout):
            InstanceOwnership(state_dir / "imports")
        raise ValueError("synthetic service construction failure")

    monkeypatch.setattr(provider_runtime, "SessionProviderControlService", fail_constructor)
    with pytest.raises(ValueError, match="synthetic") as _failure:
        create_provider_control_service(object(), [instance])

    InstanceOwnership(state_dir / "imports").close()


if __name__ == "__main__":
    pytest_bazel.main()
