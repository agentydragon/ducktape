"""Pydantic models for Gmail API message and filter resources.

Label models and helpers live in `gmail_api.labels`.
See: https://developers.google.com/gmail/api/reference/rest
"""

from pydantic import ConfigDict, Field

from gmail_api.filters import FilterCriteria as ApiFilterCriteria
from gmail_api.messages import MessagePartHeader
from gmail_api.model import GmailModel


class GmailMessageMinimal(GmailModel):
    """Metadata used by the archiver from messages fetched with format=raw.

    Gmail's Message resource also supplies threadId and snippet. The archiver
    ignores both. See gmail_api.messages.Message for the full REST model.

    For metadata-only messages with headers, use GmailMessageWithHeaders.
    """

    id: str
    label_ids: list[str] = Field(default_factory=list)
    internal_date: str  # milliseconds since epoch as string


class GmailMessagePayload(GmailModel):
    """Payload section of Gmail message (format=metadata)."""

    headers: list[MessagePartHeader] = Field(default_factory=list)


class GmailMessageWithHeaders(GmailMessageMinimal):
    """Gmail message with headers from API response (format=metadata).

    Use this when you need Subject, From, Date, etc. headers but not the body.
    """

    payload: GmailMessagePayload = Field(default_factory=GmailMessagePayload)

    def get_header(self, name: str) -> str | None:
        """Get a header value by name (case-sensitive)."""
        for h in self.payload.headers:
            if h.name == name:
                return h.value
        return None

    @property
    def subject(self) -> str:
        return self.get_header("Subject") or ""

    @property
    def sender(self) -> str:
        return self.get_header("From") or ""

    @property
    def date_header(self) -> str | None:
        return self.get_header("Date")


class FilterCriteria(ApiFilterCriteria):
    """Reject unknown criteria so local replay cannot match more messages than the Gmail filter."""

    model_config = ConfigDict(extra="forbid")


class FilterAction(GmailModel):
    """Gmail filter actions to perform on matching messages."""

    add_label_ids: list[str] = Field(default_factory=list)
    remove_label_ids: list[str] = Field(default_factory=list)
    forward: str | None = None


class GmailFilter(GmailModel):
    """Gmail filter resource."""

    id: str | None = None
    criteria: FilterCriteria = Field(default_factory=FilterCriteria)
    action: FilterAction = Field(default_factory=FilterAction)


class CreateFilterRequest(GmailModel):
    """Request body for creating a filter."""

    criteria: FilterCriteria
    action: FilterAction
