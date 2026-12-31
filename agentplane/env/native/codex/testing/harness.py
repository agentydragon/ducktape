"""The pinned Codex app-server binary wired to the typed Responses fixture."""

from __future__ import annotations

from contextlib import AbstractAsyncContextManager
from dataclasses import dataclass
from pathlib import Path

from agentplane.env.native.codex import scenarios
from agentplane.env.native.codex.testing import async_run
from agentplane.env.native.codex.testing.dynamic_tools import DynamicToolServer
from agentplane.env.native.codex.testing.model import EFFORT, MODEL
from agentplane.env.native.codex.testing.responses import OpenAIResponses


@dataclass(frozen=True)
class CodexHarness:
    workspace: Path
    logs: Path
    codex_home: Path
    binary: str
    base_environment: dict[str, str]

    def start(
        self,
        openai_responses: OpenAIResponses,
        *,
        effort: str | None = EFFORT,
        persist: bool = False,
        config: dict[str, object] | None = None,
        instructions: str = "",
        resume_thread_id: str | None = None,
        resume_base_instructions: str = "",
        resume_instructions: str = "",
        dynamic_tools: DynamicToolServer | None = None,
        websockets: bool = False,
        model_catalog_url: str | None = None,
    ) -> AbstractAsyncContextManager[async_run.CodexRun]:
        endpoint = f"{openai_responses.origin}/v1"
        environment = {
            **self.base_environment,
            **scenarios.environment(endpoint=endpoint, token="test-key", codex_home=str(self.codex_home)),
        }
        command = scenarios.command(
            self.binary,
            endpoint=endpoint,
            max_retries=scenarios.MAX_RETRIES,
            model_catalog_url=model_catalog_url,
            websockets=websockets,
        )
        return async_run.CodexRun.start(
            self.logs,
            command,
            cwd=self.workspace,
            environment=environment,
            thread_cwd=str(self.workspace),
            model=MODEL,
            effort=effort,
            persist=persist,
            config=config,
            instructions=instructions,
            resume_thread_id=resume_thread_id,
            resume_base_instructions=resume_base_instructions,
            resume_instructions=resume_instructions,
            responder=dynamic_tools.respond if dynamic_tools is not None else None,
            dynamic_tools=dynamic_tools.specs() if dynamic_tools is not None else None,
        )
