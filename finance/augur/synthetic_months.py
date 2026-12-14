"""Calendar axes for synthetic Augur histories and fit fixtures."""

from datetime import date

from finance.calendar_months import offset_calendar_month


def month_sequence(count: int, start_year: int = 1900) -> list[date]:
    """Consecutive month starts from January of start_year."""
    start = date(start_year, 1, 1)
    return [offset_calendar_month(start, index) for index in range(count)]


def month_labels(count: int) -> tuple[str, ...]:
    """Synthetic HistoricalSeries labels from January 2000."""
    return tuple(f"{month:%Y-%m}" for month in month_sequence(count, start_year=2000))
