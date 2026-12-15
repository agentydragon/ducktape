"""Pydantic models mirroring Gmail's filter REST resources.

https://developers.google.com/gmail/api/reference/rest/v1/users.settings.filters
"""

from enum import StrEnum

from pydantic import Field

from gmail_api.model import GmailModel


class SizeComparison(StrEnum):
    """`sizeComparison` for `FilterCriteria.size` — whether the size is under or over."""

    SMALLER = "smaller"
    LARGER = "larger"


class FilterCriteria(GmailModel):
    """Message-matching criteria for a filter (`users.settings.filters` `criteria`)."""

    from_: str | None = Field(default=None, alias="from", description="The sender.")
    to: str | None = Field(default=None, description="The recipient.")
    subject: str | None = None
    query: str | None = Field(default=None, description="Gmail search query, only return messages matching it.")
    negated_query: str | None = Field(
        default=None, description="Gmail search query, only return messages NOT matching it."
    )
    has_attachment: bool | None = None
    exclude_chats: bool | None = None
    size: int | None = Field(default=None, description="Message size in bytes; paired with `size_comparison`.")
    size_comparison: SizeComparison | None = None


class FilterAction(GmailModel):
    """Action a filter performs on its matched messages (`users.settings.filters` `action`)."""

    add_label_ids: list[str] | None = None
    remove_label_ids: list[str] | None = None
    forward: str | None = Field(default=None, description="Email address to forward matched messages to.")


class GmailFilter(GmailModel):
    """Gmail filter resource."""

    id: str
    criteria: FilterCriteria = Field(default_factory=FilterCriteria)
    action: FilterAction = Field(default_factory=FilterAction)
