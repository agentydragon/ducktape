"""Pydantic models and helpers for Gmail label resources.

See: https://developers.google.com/gmail/api/reference/rest/v1/users.labels
"""

from enum import StrEnum

from gmail_api.model import GmailModel


class LabelType(StrEnum):
    SYSTEM = "system"
    USER = "user"


class LabelListVisibility(StrEnum):
    LABEL_SHOW = "labelShow"
    LABEL_SHOW_IF_UNREAD = "labelShowIfUnread"
    LABEL_HIDE = "labelHide"


class MessageListVisibility(StrEnum):
    SHOW = "show"
    HIDE = "hide"


class GmailLabel(GmailModel):
    """Gmail label resource."""

    id: str
    name: str
    type: LabelType | None = None
    message_list_visibility: MessageListVisibility | None = None
    label_list_visibility: LabelListVisibility | None = None
    messages_total: int | None = None
    messages_unread: int | None = None
    threads_total: int | None = None
    threads_unread: int | None = None
    color: dict | None = None


class CreateLabelRequest(GmailModel):
    """Request body for creating a label."""

    name: str
    label_list_visibility: LabelListVisibility = LabelListVisibility.LABEL_SHOW
    message_list_visibility: MessageListVisibility = MessageListVisibility.SHOW


class PatchLabelRequest(GmailModel):
    """Partial-update body for `users.labels.patch` — every field optional (only the set
    fields change)."""

    name: str | None = None
    label_list_visibility: LabelListVisibility | None = None
    message_list_visibility: MessageListVisibility | None = None


class SystemLabel(StrEnum):
    """Gmail system label IDs."""

    INBOX = "INBOX"
    SPAM = "SPAM"
    TRASH = "TRASH"
    UNREAD = "UNREAD"
    STARRED = "STARRED"
    IMPORTANT = "IMPORTANT"
    SENT = "SENT"
    DRAFT = "DRAFT"
    CATEGORY_PERSONAL = "CATEGORY_PERSONAL"
    CATEGORY_SOCIAL = "CATEGORY_SOCIAL"
    CATEGORY_PROMOTIONS = "CATEGORY_PROMOTIONS"
    CATEGORY_UPDATES = "CATEGORY_UPDATES"
    CATEGORY_FORUMS = "CATEGORY_FORUMS"


SYSTEM_LABEL_IDS = set(SystemLabel)


def is_system_label(label_id: str) -> bool:
    """Check if a label ID is a system label."""
    return label_id in SYSTEM_LABEL_IDS


def resolve_label_id(name: str, label_map: dict[str, str]) -> str:
    """Return system IDs unchanged, resolve user-label names, or raise ``ValueError``."""
    if is_system_label(name):
        return name
    if name in label_map:
        return label_map[name]
    raise ValueError(f"Label '{name}' not found. Create it first.")
