"""Planner for archiving old USPS Informed Delivery emails."""

import re
from datetime import datetime

from gmail_archiver.date_patterns import DAYS_OF_WEEK, MONTHS
from gmail_archiver.models import Email
from gmail_archiver.planners.age_archive import AgeArchivePlanner

# Subject patterns:
#   - "USPS® Expected Delivery by Thursday, December 18, 2025 arriving by 9:00pm"
#   - "USPS® Expected Delivery on Monday, December 15, 2025 arriving by 7:20pm"
_DATE_PATTERN = re.compile(rf"(?:by|on)\s+({DAYS_OF_WEEK},\s+{MONTHS}\s+\d+,\s+\d{{4}})", re.IGNORECASE)


def parse_delivery_date(email: Email) -> datetime | None:
    if not (match := _DATE_PATTERN.search(email.subject)):
        return None

    try:
        return datetime.strptime(match.group(1), "%A, %B %d, %Y")  # e.g., "Thursday, December 18, 2025"
    except ValueError:
        return None


INFORMED_DELIVERY = AgeArchivePlanner(
    name="USPS Informed Delivery",
    label="batch/usps-informed-delivery",
    days_threshold=7,
    date_of=parse_delivery_date,
    missing_date_reason="Could not parse delivery date",
    archive_item_plural="deliveries",
)
