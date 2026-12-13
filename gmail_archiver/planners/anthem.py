"""Anthem retention windows run from the email's Date header."""

from gmail_archiver.planners.age_archive import AgeArchivePlanner

EOBS = AgeArchivePlanner(
    name="Anthem EOBs",
    label="insurance/anthem/eob",
    days_threshold=180,  # Keep EOBs through the dispute window.
    date_of=lambda email: email.date,
    missing_date_reason="No received date found",
    archive_item_plural="EOBs",
)

REIMBURSEMENTS = AgeArchivePlanner(
    name="Anthem reimbursements",
    label="insurance/anthem/reimbursement",
    days_threshold=30,
    date_of=lambda email: email.date,
    missing_date_reason="No email date found",
    archive_item_plural="reimbursements",
)
