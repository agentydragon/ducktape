"""Offline contract tests for the SBBI Aaa evidence boundary."""

from __future__ import annotations

from datetime import date
from pathlib import Path

import pytest
import pytest_bazel

from finance.augur.study.sbbi.long_term_corporate import reproduce
from finance.augur.testing.source_bytes import counting_source_bytes
from finance.calendar_months import month_starts
from finance.evidence import loading, sources


def test_reproduction_reads_only_aaa_and_keeps_the_original_study_span(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    months = month_starts(date(1926, 7, 1), date(1987, 12, 1))
    rows = "\n".join(f"{observed.isoformat()},6.0" for observed in months)
    (tmp_path / sources.FRED_AAA.output_filename).write_text(f"observation_date,AAA\n{rows}\n")

    reads: list[sources.EvidenceSource] = []
    monkeypatch.setattr(loading, "source_bytes", counting_source_bytes(reads))
    annual_returns = reproduce(tmp_path)

    assert reads == [sources.FRED_AAA]
    assert min(annual_returns) == 1927
    assert max(annual_returns) == 1987
    assert len(annual_returns) == 61


if __name__ == "__main__":
    pytest_bazel.main()
