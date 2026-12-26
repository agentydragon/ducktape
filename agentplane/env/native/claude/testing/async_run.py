"""A test-only Claude Code run with typed, independent observations of its native trace."""

from __future__ import annotations

from collections.abc import AsyncIterator, Mapping
from contextlib import asynccontextmanager
from dataclasses import dataclass
from pathlib import Path
from typing import Any

from agentplane.env.native.claude import blocks, driver, wire
from agentplane.env.native.claude.scenarios import HOOK_EVENTS
from agentplane.env.native.testing.async_process import AsyncNativeProcess, FrameCursor, FrameResponder


class ClaudeEvents:
    """One cursor over a Claude run's append-only native event trace."""

    def __init__(self, frames: FrameCursor):
        self._frames = frames

    async def next(self) -> wire.ClaudeFrame:
        return wire.parse_frame(await self._frames.next())

    async def lifecycle(self, command_uuid: str, state: wire.CommandState) -> wire.CommandLifecycleFrame:
        while True:
            match await self.next():
                case wire.CommandLifecycleFrame(command_uuid=received, state=received_state) as frame:
                    if received == command_uuid and received_state is state:
                        return frame

    async def result(self) -> wire.ResultFrame:
        while True:
            match await self.next():
                case wire.ResultFrame() as frame:
                    return frame

    async def active(self) -> wire.StreamEventFrame | wire.AssistantFrame:
        while True:
            match await self.next():
                case wire.StreamEventFrame() as frame:
                    return frame
                case wire.AssistantFrame(message=wire.AssistantMessage(content=content)) as frame:
                    if any(isinstance(block, blocks.ToolUseBlock) for block in content):
                        return frame


class ClaudeInput:
    """One submitted user input and the events emitted after its submission."""

    def __init__(self, frame: wire.UserInput, events: ClaudeEvents):
        self.frame = frame
        self._events = events

    @property
    def uuid(self) -> str:
        return self.frame.uuid

    async def lifecycle(self, state: wire.CommandState) -> wire.CommandLifecycleFrame:
        return await self._events.lifecycle(self.uuid, state)

    async def result(self) -> wire.ResultFrame:
        return await self._events.result()

    async def active(self) -> wire.StreamEventFrame | wire.AssistantFrame:
        return await self._events.active()


@dataclass(eq=False, repr=False)
class ClaudeRun:
    """One native Claude harness process, including its stream-json initialization handshake."""

    _process: AsyncNativeProcess
    _hooks: bool
    _sdk_mcp_servers: list[str] | None

    @classmethod
    @asynccontextmanager
    async def start(
        cls,
        logs: Path,
        command: list[str],
        *,
        cwd: Path,
        environment: Mapping[str, str],
        responder: FrameResponder | None = None,
        hooks: bool = False,
        sdk_mcp_servers: list[str] | None = None,
        initialize: bool = True,
    ) -> AsyncIterator[ClaudeRun]:
        async with AsyncNativeProcess(
            logs, command, cwd=cwd, environment=dict(environment), frame_responder=responder
        ) as process:
            run = cls(process, hooks, sdk_mcp_servers)
            if initialize:
                await run.initialize()
            yield run

    @property
    def running(self) -> bool:
        return self._process.alive()

    def events(self) -> ClaudeEvents:
        return ClaudeEvents(self._process.frames())

    def native_frames(self) -> list[dict[str, Any]]:
        return self._process.stdout_frames()

    def frames(self) -> FrameCursor:
        return self._process.frames()

    async def initialize(self) -> wire.ControlResponseFrame:
        request = driver.initialize(
            hooks={event: [f"capture-{event}"] for event in HOOK_EVENTS} if self._hooks else None,
            sdk_mcp_servers=self._sdk_mcp_servers,
        )
        # Resuming can emit task-notification results before the initialization reply. Only this
        # request's control response completes the handshake; EOF or the request timeout handles a
        # process that never sends it.
        response = await self._request(request)
        if response.response.subtype == "error":
            raise RuntimeError(f"Claude initialization rejected: {response.response.error}")
        return response

    async def send(self, text: str) -> ClaudeInput:
        return await self.send_frame(driver.user_frame(text))

    async def send_frame(self, frame: wire.UserInput) -> ClaudeInput:
        """Send a constructed user frame verbatim for bounded protocol probes."""
        events = self.events()
        await self._process.send(frame)
        return ClaudeInput(frame, events)

    async def send_many(self, texts: list[str]) -> list[ClaudeInput]:
        events = [self.events() for _ in texts]
        frames = [driver.user_frame(text) for text in texts]
        for frame in frames:
            await self._process.send(frame)
        return [ClaudeInput(frame, observer) for frame, observer in zip(frames, events, strict=True)]

    async def interrupt(self, *, cancel_queued: bool) -> wire.ControlResponseFrame:
        return await self._request(driver.interrupt(cancel_queued=cancel_queued))

    async def set_model(self, model: str) -> wire.ControlResponseFrame:
        return await self._request(driver.set_model(model))

    async def set_effort(self, effort: str) -> wire.ControlResponseFrame:
        return await self._request(driver.set_effort(effort))

    async def crash(self) -> int:
        return await self._process.crash()

    async def _request(
        self,
        request: wire.InitializeRequest | wire.InterruptRequest | wire.SetModelRequest | wire.ApplyFlagSettingsRequest,
    ) -> wire.ControlResponseFrame:
        """Send one control request and return the control response that names its `request_id`."""
        receipt = await self._process.request(
            request, matches=lambda frame: _is_control_response(frame, request.request_id)
        )
        return wire.ControlResponseFrame.model_validate(receipt.frame)


def _is_control_response(frame: dict[str, Any], request_id: str) -> bool:
    response = frame.get("response")
    return (
        frame.get("type") == "control_response"
        and isinstance(response, dict)
        and response.get("request_id") == request_id
    )
