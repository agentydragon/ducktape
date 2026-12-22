from __future__ import annotations

import json
from pathlib import Path

import numpy as np
import pytest
import pytest_bazel

from finance.augur.fit.data import aligned_as_of_observations, load_evidence, load_evidence_segments
from finance.augur.model.conditioning import ObservationUnits
from finance.augur.model.series import SP500_KEY, HomeValueKey, RentKey
from finance.evidence import loading, sources


def test_configured_evidence_source_errors_raise_by_default(synthetic_evidence_dir: Path) -> None:
    (synthetic_evidence_dir / sources.YAHOO_SPY.output_filename).write_text("{not json")
    with pytest.raises(json.JSONDecodeError):
        load_evidence()


def test_spy_needs_daily_depth_even_with_enough_months(synthetic_evidence_dir: Path) -> None:
    path = synthetic_evidence_dir / sources.YAHOO_SPY.output_filename
    payload = json.loads(path.read_text())
    result = payload["chart"]["result"][0]
    result["timestamp"] = result["timestamp"][::4]
    closes = result["indicators"]["adjclose"][0]
    closes["adjclose"] = closes["adjclose"][::4]
    path.write_text(json.dumps(payload))
    with pytest.raises(ValueError, match="1000"):
        load_evidence()


def test_full_fit_requires_36_returns_but_fred_only_accepts_36_levels(synthetic_evidence_dir: Path) -> None:
    path = synthetic_evidence_dir / sources.FRED_CPI.output_filename
    header, *rows = path.read_text().splitlines()
    path.write_text("\n".join([header, *rows[-36:]]) + "\n")
    history, _ = load_evidence(fred_only=True)
    assert len(history.months) == 36
    with pytest.raises(ValueError, match="35 aligned"):
        load_evidence()


def test_explicit_fred_only_evidence_uses_fred_anchors(synthetic_evidence_dir: Path) -> None:
    historical, evidence = load_evidence(fred_only=True)

    # Both sides carry the SAME typed keys — no wire-id round trip between them. This used to
    # assert `tuple(f.wire_id for f in historical.series_names) == evidence.series_names`, which
    # is exactly the flatten-and-reparse the typing removed.
    assert historical.series_names == evidence.series_names
    assert evidence.monthly_log_returns.shape[0] == len(evidence.monthly_return_months)
    assert set(evidence.latest_observations) == set(evidence.series_names)
    assert evidence.latest_observations[SP500_KEY].source_id == f"public:{sources.FRED_SP500.provenance_label}"
    assert all(point.units == ObservationUnits.INDEX_POINTS for point in evidence.latest_observations.values())
    for factor, point in evidence.latest_observations.items():
        if isinstance(factor, HomeValueKey):
            assert point.source_id == f"public:{sources.FRED_SFXRSA.provenance_label}"


def test_fred_only_dated_levels_preserve_gap_without_fabricating_a_return(synthetic_evidence_dir: Path) -> None:
    cpi_path = synthetic_evidence_dir / sources.FRED_CPI.output_filename
    lines = cpi_path.read_text().splitlines()
    cpi_path.write_text("\n".join(line for line in lines if not line.startswith("2025-10-")) + "\n")

    history, evidence = load_evidence_segments(fred_only=True)

    assert history.gaps[0].before_month == "2025-09"
    assert history.gaps[0].after_month == "2025-11"
    assert history.gaps[0].missing_months == ("2025-10",)
    assert all(len(segment.months) == segment.end_index - segment.start_index + 1 for segment in history.segments)
    assert "2025-10" not in evidence.monthly_return_months
    assert "2025-11" not in evidence.monthly_return_months
    assert "2025-12" in evidence.monthly_return_months


def test_full_evidence_history_keeps_each_return_on_its_calendar_month(synthetic_evidence_dir: Path) -> None:
    historical, evidence = load_evidence()

    assert historical.months[1:] == evidence.monthly_return_months
    np.testing.assert_allclose(np.diff(np.log(historical.levels), axis=0), evidence.monthly_log_returns)


@pytest.mark.parametrize("fred_only", [False, True])
def test_missing_cpi_month_is_rejected_by_both_loaders(synthetic_evidence_dir: Path, fred_only: bool) -> None:
    cpi_path = synthetic_evidence_dir / sources.FRED_CPI.output_filename
    lines = cpi_path.read_text().splitlines()
    cpi_path.write_text("\n".join(line for line in lines if not line.startswith("2025-10-")) + "\n")

    with pytest.raises(ValueError, match="calendar gaps"):
        load_evidence(fred_only=fred_only)

    segmented, evidence = load_evidence_segments(fred_only=fred_only)
    assert segmented.gaps[0].missing_months == ("2025-10",)
    assert segmented.transition_pairs
    assert len(segmented.transition_pairs) == len(evidence.monthly_return_months)
    np.testing.assert_array_equal(segmented.levels, evidence.monthly_level_values)
    assert segmented.months == evidence.monthly_level_months
    expected_returns = np.asarray(
        [np.log(segmented.levels[end]) - np.log(segmented.levels[start]) for start, end in segmented.transition_pairs]
    )
    np.testing.assert_allclose(expected_returns, evidence.monthly_log_returns)


def test_fred_only_preserves_a_negative_latest_mortgage_rate(synthetic_evidence_dir: Path) -> None:
    mortgage_path = synthetic_evidence_dir / sources.FRED_MORTGAGE30.output_filename
    rows = mortgage_path.read_text().splitlines()
    rows[-1] = f"{rows[-1].split(',')[0]},-0.25"
    mortgage_path.write_text("\n".join(rows) + "\n")

    _, evidence = load_evidence(fred_only=True)

    assert evidence.current_mortgage30_rate_pct == -0.25


@pytest.mark.parametrize("fred_only", [False, True])
@pytest.mark.parametrize("invalid_index", ["0", "-1"])
def test_fred_price_indices_must_be_positive_before_log_returns(
    synthetic_evidence_dir: Path, fred_only: bool, invalid_index: str
) -> None:
    cpi_path = synthetic_evidence_dir / sources.FRED_CPI.output_filename
    rows = cpi_path.read_text().splitlines()
    rows[-1] = f"{rows[-1].split(',')[0]},{invalid_index}"
    cpi_path.write_text("\n".join(rows) + "\n")

    with pytest.raises(ValueError, match="finite positive levels"):
        load_evidence(fred_only=fred_only)


def test_full_evidence_anchors_preserve_actual_source_units(synthetic_evidence_dir: Path) -> None:
    _, evidence = load_evidence()
    assert set(evidence.latest_observations) == set(evidence.series_names)
    assert evidence.latest_observations[SP500_KEY].source_id == f"public:{sources.YAHOO_SPY.provenance_label}"
    assert evidence.latest_observations[SP500_KEY].units == ObservationUnits.USD_PER_UNIT
    for factor, point in evidence.latest_observations.items():
        if isinstance(factor, HomeValueKey):
            assert point.units == ObservationUnits.USD
            assert point.source_id == f"public:{sources.ZILLOW_ZHVI.provenance_label}"
        if isinstance(factor, RentKey):
            assert point.units == ObservationUnits.USD_PER_MONTH
            assert point.source_id == f"public:{sources.ZILLOW_ZORI.provenance_label}"


def test_vecm_anchors_use_one_common_month_and_spy_adjusted_levels(synthetic_evidence_dir: Path) -> None:
    history, evidence = load_evidence_segments()
    anchors = aligned_as_of_observations(evidence)
    as_of = history.months[-1]
    sp500_index = evidence.series_names.index(SP500_KEY)

    assert {point.observed_at.isoformat() for point in anchors.values()} == {f"{as_of}-01"}
    assert anchors[SP500_KEY].source_id == f"public:{sources.YAHOO_SPY.provenance_label}"
    assert anchors[SP500_KEY].units == ObservationUnits.USD_PER_UNIT
    assert anchors[SP500_KEY].value == pytest.approx(evidence.monthly_level_values[-1, sp500_index])


def test_full_evidence_reads_each_zillow_table_once_for_all_cities(
    monkeypatch: pytest.MonkeyPatch, synthetic_evidence_dir: Path
) -> None:
    original = loading.source_bytes
    reads: list[sources.EvidenceSource] = []

    def track(evidence_dir: Path, source: sources.EvidenceSource) -> bytes:
        reads.append(source)
        return original(evidence_dir, source)

    monkeypatch.setattr(loading, "source_bytes", track)
    _, evidence = load_evidence()
    assert reads.count(sources.ZILLOW_ZHVI) == 1
    assert reads.count(sources.ZILLOW_ZORI) == 1
    assert len(reads) == len(set(reads))
    for kind in (HomeValueKey, RentKey):
        by_city = {
            (point.region_name, point.region_state): point.value
            for key, point in evidence.latest_observations.items()
            if isinstance(key, kind)
        }
        assert by_city["San Francisco", "CA"] != by_city["Vallejo", "CA"]


if __name__ == "__main__":
    pytest_bazel.main()
