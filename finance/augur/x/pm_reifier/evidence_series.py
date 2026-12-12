"""Monthly macro series for the pm_reifier backtests, read from the augur evidence checkout.

Reads the scraped exogenous evidence at `AUGUR_EVIDENCE_DIR` (the git-synced augur-evidence
dir, same mechanism as the app) instead of live-fetching from FRED/Yahoo — the daily scraper
already maintains these series, so the backtests don't duplicate that fetch.
"""

from __future__ import annotations

from collections.abc import Iterator

from finance.evidence import sources as es
from finance.evidence.loading import evidence_dir_from_env, read_monthly_levels

T0 = "2024-06"  # glm-4.5's leakage-probed cutoff. Both one-step backtests start after it.
N_HIST = 24

# pm_reifier wire id -> the scraped EvidenceSource that backs it. (rent:sf_ca now tracks the SF
# rent CPI rather than the old national proxy; sp500 reads FRED's S&P 500 index.)
WIRE_SOURCES: dict[str, es.EvidenceSource] = {
    "inflation": es.FRED_CPI,
    "sp500": es.FRED_SP500,
    "crypto:BTC": es.YAHOO_BTC,
    "home_value:sf_ca": es.FRED_SFXRSA,
    "rent:sf_ca": es.FRED_SF_RENT_CPI,
}


def monthly_levels_by_wire() -> dict[str, dict[str, float]]:
    """wire -> {YYYY-MM: raw level}, last observation per calendar month."""
    return {
        wire: {
            level.month.strftime("%Y-%m"): level.value for level in read_monthly_levels(evidence_dir_from_env(), source)
        }
        for wire, source in WIRE_SOURCES.items()
    }


def common_months(levels: dict[str, dict[str, float]]) -> list[str]:
    """Sorted YYYY-MM labels with observations for every series."""
    return sorted(set.intersection(*(set(series) for series in levels.values())))


def one_step_windows(levels: dict[str, dict[str, float]]) -> Iterator[tuple[str, list[str]]]:
    """Pair each post-cutoff target with the last N_HIST complete observations strictly before it."""
    months = common_months(levels)
    for i, target in enumerate(months[N_HIST:], start=N_HIST):
        if target > T0:
            yield target, months[i - N_HIST : i]
