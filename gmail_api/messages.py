"""Pydantic models mirroring Gmail's message and draft REST resources.

https://developers.google.com/gmail/api/reference/rest/v1/users.messages
"""

from __future__ import annotations

from pydantic import Field

from gmail_api.model import GmailModel


class MessagePartHeader(GmailModel):
    name: str
    value: str


class MessagePartBody(GmailModel):
    attachment_id: str | None = None
    size: int | None = None
    data: str | None = Field(default=None, description="base64url-encoded bytes, exactly as Gmail returns them.")


class MessagePart(GmailModel):
    part_id: str | None = None
    mime_type: str | None = None
    filename: str | None = None
    headers: list[MessagePartHeader] | None = None
    body: MessagePartBody | None = None
    parts: list[MessagePart] | None = None


class Message(GmailModel):
    id: str
    thread_id: str | None = None
    label_ids: list[str] | None = None
    snippet: str | None = None
    history_id: str | None = None
    internal_date: str | None = None
    payload: MessagePart | None = None
    size_estimate: int | None = None
    raw: str | None = Field(default=None, description="Full RFC 2822 message, base64url — present only for format=raw.")


class Draft(GmailModel):
    id: str
    message: Message | None = None
