"""Planner for archiving old DBSA SF event reminder emails."""

import asyncio
from datetime import datetime

from gmail_archiver.event_classifier import DBSASFGroupReminderData, EmailTemplateExtractor
from gmail_archiver.models import Email
from gmail_archiver.planners.age_archive import AgeArchivePlanner


def events(extractor: EmailTemplateExtractor) -> AgeArchivePlanner:
    def event_date(message: Email) -> datetime | None:
        extraction = asyncio.run(extractor.extract(message, use_cache=True))
        return extraction.data.event_datetime if isinstance(extraction.data, DBSASFGroupReminderData) else None

    return AgeArchivePlanner(
        name="DBSA SF events",
        label="events/dbsa-sf",
        days_threshold=1,
        date_of=event_date,
        missing_date_reason="No event date found",
        archive_item_plural="event reminders",
    )
