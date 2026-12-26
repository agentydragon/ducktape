"""The Anthropic Messages request body Claude Code sends, as typed markers a test asserts on."""

from __future__ import annotations

from typing import Annotated, Literal

from pydantic import BaseModel, Field

from agentplane.env.native.claude.blocks import TextBlock, ThinkingBlock, ToolResultBlock, ToolUseBlock

ContentBlock = Annotated[TextBlock | ThinkingBlock | ToolUseBlock | ToolResultBlock, Field(discriminator="type")]

# Claude Code can send harness context as a system message after the user's: in a k3s acceptance run,
# the agent types its Agent tool can start.
Role = Literal["user", "assistant", "system"]


class Message(BaseModel):
    role: Role
    content: str | list[ContentBlock]

    @property
    def blocks(self) -> list[ContentBlock]:
        return [TextBlock(type="text", text=self.content)] if isinstance(self.content, str) else self.content


class Tool(BaseModel):
    name: str


class ThinkingConfig(BaseModel):
    type: Literal["enabled", "disabled", "adaptive"]


class MessagesRequest(BaseModel):
    model: str
    stream: bool
    system: str | list[TextBlock]
    messages: list[Message]
    tools: list[Tool] = []
    thinking: ThinkingConfig
    output_config: dict[str, str] | None = None

    @property
    def tool_names(self) -> list[str]:
        return [tool.name for tool in self.tools]

    @property
    def system_text(self) -> str:
        return self.system if isinstance(self.system, str) else "\n".join(block.text for block in self.system)

    def texts(self, role: Role) -> list[str]:
        return [
            block.text
            for message in self.messages
            if message.role == role
            for block in message.blocks
            if isinstance(block, TextBlock)
        ]

    @property
    def last_message(self) -> Message:
        return self.messages[-1]

    @property
    def tool_results(self) -> list[ToolResultBlock]:
        """Tool results in the final user message, in tool_use order."""
        return [block for block in self.last_message.blocks if isinstance(block, ToolResultBlock)]

    @property
    def assistant_blocks(self) -> list[ContentBlock]:
        return [block for message in self.messages if message.role == "assistant" for block in message.blocks]

    @property
    def tool_uses(self) -> list[ToolUseBlock]:
        return [block for block in self.assistant_blocks if isinstance(block, ToolUseBlock)]

    @property
    def thinking_blocks(self) -> list[ThinkingBlock]:
        return [block for block in self.assistant_blocks if isinstance(block, ThinkingBlock)]
