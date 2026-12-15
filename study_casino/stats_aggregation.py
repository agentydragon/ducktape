"""Empirical / theoretical per-game stats over server-resolved `game_events`."""

from __future__ import annotations

from collections import Counter, defaultdict
from collections.abc import Callable, Iterable, Sequence
from dataclasses import dataclass
from datetime import UTC, datetime
from itertools import repeat
from typing import get_args

from study_casino.events import BlackjackOutcome, GameEventRead, GameOutcome, RouletteOutcome, SlotsOutcome
from study_casino.games import theoretical_bucket_rtp
from study_casino.models import BlackjackOutcomeKind, Game, RouletteBetType, SlotsPayoutKind
from study_casino.stats import (
    SERVER_RESOLVED_SINCE_DATE,
    BlackjackOutcomeFreq,
    BlackjackSlice,
    BlackjackStats,
    BlackjackSummary,
    GameStats,
    TimeBucketStats,
    WagerBucketStats,
)

# Buckets are keyed by the typed outcome vocabularies (models.py) so mypy
# proves the keys agree with what games.py emits into outcome_json.
_ROULETTE_BUCKET_LABELS: dict[RouletteBetType, str] = {
    "red": "Red",
    "black": "Black",
    "odd": "Odd",
    "even": "Even",
    "low": "Low (1-18)",
    "high": "High (19-36)",
    "dozen1": "1st dozen",
    "dozen2": "2nd dozen",
    "dozen3": "3rd dozen",
    "number": "Single number",
}
# Key order derives from the Literal, so a new bet type without a label
# fails at import instead of silently dropping a bucket.
_ROULETTE_BUCKETS: list[tuple[RouletteBetType, str]] = [
    (bet_type, _ROULETTE_BUCKET_LABELS[bet_type]) for bet_type in get_args(RouletteBetType)
]
_SLOTS_BUCKETS: list[tuple[SlotsPayoutKind, str]] = [("triple", "Triple"), ("pair", "Pair"), ("none", "No match")]
# Display order (best outcome first), not Literal order.
_BLACKJACK_BUCKETS: list[tuple[BlackjackOutcomeKind, str]] = [
    ("blackjack", "Blackjack"),
    ("win", "Win"),
    ("dealerBust", "Dealer bust"),
    ("push", "Push"),
    ("lose", "Lose"),
    ("bust", "Bust"),
]


@dataclass(frozen=True)
class _TheoreticalStats:
    payout_rate: float | None
    rtp: float | None
    expected_returned: float | None = None
    fair_win_lower_tail_probability: float | None = None


def _roulette_bucket_key(outcome: GameOutcome) -> str | None:
    return outcome.bet_type if isinstance(outcome, RouletteOutcome) else None


def _slots_bucket_key(outcome: GameOutcome) -> str | None:
    return outcome.payout_kind if isinstance(outcome, SlotsOutcome) else None


def _blackjack_bucket_key(outcome: GameOutcome) -> str | None:
    return outcome.outcome if isinstance(outcome, BlackjackOutcome) else None


def _aggregate_game(
    events: list[GameEventRead],
    game: Game,
    bucket_defs: Sequence[tuple[str, str]],
    bucket_key: Callable[[GameOutcome], str | None],
    theoretical: dict[tuple[str, str], tuple[float, float]],
) -> GameStats:
    game_events = [e for e in events if e.game == game]
    by_key: dict[str, list[GameEventRead]] = {key: [] for key, _ in bucket_defs}
    for e in game_events:
        key = bucket_key(e.outcome)
        if key is None or key not in by_key:
            continue
        by_key[key].append(e)

    buckets = [
        _bucket_stats(key, label, by_key[key], _theoretical_bucket(game, by_key[key], theoretical.get((game, key))))
        for key, label in bucket_defs
    ]
    total_theoretical = _roulette_total_theory(game_events, theoretical) if game == "roulette" else None
    total = _bucket_stats("__total__", "All actual wagers", game_events, total_theoretical)

    # Timeline never crosses below the data-collection cutoff — defensive
    # against a backfilled `server_resolved` row whose `occurred_at_ms`
    # somehow predates 2026-05-07.
    by_day: defaultdict[str, list[GameEventRead]] = defaultdict(list)
    for e in game_events:
        day = datetime.fromtimestamp(e.occurred_at_ms / 1000.0, tz=UTC).date().isoformat()
        if day < SERVER_RESOLVED_SINCE_DATE:
            continue
        by_day[day].append(e)
    timeline = [_time_bucket_stats(day, by_day[day]) for day in sorted(by_day)]

    return GameStats(game=game, total=total, buckets=buckets, timeline=timeline)


def _bucket_stats(
    key: str, label: str, events: list[GameEventRead], theoretical: _TheoreticalStats | None
) -> WagerBucketStats:
    count = len(events)
    wins = sum(1 for e in events if e.payout_tokens > 0)
    wagered = sum(e.wager_credits for e in events)
    returned = sum(e.payout_tokens for e in events)
    net = returned - wagered
    payout_rate = (wins / count) if count > 0 else None
    rtp = (returned / wagered) if wagered > 0 else None
    ev = (net / wagered) if wagered > 0 else None
    theor_p = theoretical.payout_rate if theoretical is not None else None
    theor_rtp = theoretical.rtp if theoretical is not None else None
    theor_ev = (theor_rtp - 1.0) if theor_rtp is not None else None
    expected_returned = (
        theoretical.expected_returned
        if theoretical is not None and theoretical.expected_returned is not None
        else wagered * theor_rtp
        if theor_rtp is not None
        else None
    )
    expected_net = (expected_returned - wagered) if expected_returned is not None else None
    return WagerBucketStats(
        key=key,
        label=label,
        count=count,
        wins=wins,
        wagered=wagered,
        returned=returned,
        net=net,
        expected_net=expected_net,
        payout_rate=payout_rate,
        rtp=rtp,
        ev_per_credit=ev,
        theoretical_payout_rate=theor_p,
        theoretical_rtp=theor_rtp,
        theoretical_ev_per_credit=theor_ev,
        fair_win_lower_tail_probability=theoretical.fair_win_lower_tail_probability
        if theoretical is not None
        else None,
    )


def _theoretical_bucket(
    game: Game, events: list[GameEventRead], value: tuple[float, float] | None
) -> _TheoreticalStats | None:
    if value is None:
        return None
    payout_rate, rtp = value
    return _TheoreticalStats(
        payout_rate=payout_rate,
        rtp=rtp,
        fair_win_lower_tail_probability=_fair_win_lower_tail_probability(events, repeat(payout_rate, len(events)))
        if game == "roulette"
        else None,
    )


def _roulette_total_theory(
    events: list[GameEventRead], theoretical: dict[tuple[str, str], tuple[float, float]]
) -> _TheoreticalStats | None:
    if not events:
        return None

    rates = []
    expected_returned = 0.0
    wagered = 0
    for event in events:
        if not isinstance(event.outcome, RouletteOutcome):
            return None
        theory = theoretical.get(("roulette", event.outcome.bet_type))
        if theory is None:
            return None
        payout_rate, rtp = theory
        rates.append(payout_rate)
        expected_returned += event.wager_credits * rtp
        wagered += event.wager_credits

    return _TheoreticalStats(
        payout_rate=sum(rates) / len(events),
        rtp=(expected_returned / wagered) if wagered > 0 else None,
        expected_returned=expected_returned,
        fair_win_lower_tail_probability=_fair_win_lower_tail_probability(events, rates),
    )


def _fair_win_lower_tail_probability(events: list[GameEventRead], payout_rates: Iterable[float]) -> float | None:
    """P(fair game has <= observed wins), conditioned on actual wager types."""
    if not events:
        return None
    observed_wins = sum(event.payout_tokens > 0 for event in events)
    # Counts above the observed number of wins cannot contribute to this tail on later spins.
    probabilities = [1.0] + [0.0] * observed_wins
    for spins, rate in enumerate(payout_rates, start=1):
        # Descend so both terms still describe the distribution before this spin.
        for wins in range(min(spins, observed_wins), 0, -1):
            probabilities[wins] = probabilities[wins] * (1 - rate) + probabilities[wins - 1] * rate
        probabilities[0] *= 1 - rate
    return sum(probabilities)


def _time_bucket_stats(date: str, events: list[GameEventRead]) -> TimeBucketStats:
    count = len(events)
    wins = sum(1 for e in events if e.payout_tokens > 0)
    wagered = sum(e.wager_credits for e in events)
    returned = sum(e.payout_tokens for e in events)
    return TimeBucketStats(
        date=date,
        count=count,
        wins=wins,
        wagered=wagered,
        returned=returned,
        net=returned - wagered,
        rtp=(returned / wagered) if wagered > 0 else None,
    )


# Blackjack-specific aggregators ────────────────────────────────────────────────
#
# The generic _aggregate_game treats outcome buckets like roulette bet types,
# but for blackjack the per-outcome rows are tautological (within "Win", every
# hand pays 2× wager, so Win-rate=100%, RTP=200%, EV/credit=+1.0 — by
# definition). These functions produce blackjack-relevant slices instead:
# strategy diagnostics (by dealer upcard, by doubled-or-not) where all
# outcomes can occur and the percent columns carry information.

_BJ_WIN_OUTCOMES: set[BlackjackOutcomeKind] = {"blackjack", "win", "dealerBust"}
_BJ_LOSS_OUTCOMES: set[BlackjackOutcomeKind] = {"lose", "bust"}

# 2..9 keep their literal rank; J/Q/K collapse to "10" (same value to the
# dealer); "A" is kept separate because soft-17 logic and bust risk differ
# sharply from a 10-value upcard. Order matters — displayed left-to-right.
_BJ_UPCARD_BUCKETS: list[tuple[str, str]] = [
    ("2", "2"),
    ("3", "3"),
    ("4", "4"),
    ("5", "5"),
    ("6", "6"),
    ("7", "7"),
    ("8", "8"),
    ("9", "9"),
    ("10", "10"),
    ("A", "A"),
]


def _bj_upcard_key(outcome: BlackjackOutcome) -> str | None:
    if not outcome.dealer_cards:
        return None
    rank = outcome.dealer_cards[0].rank
    if rank in ("J", "Q", "K", "10"):
        return "10"
    if rank in ("A", "2", "3", "4", "5", "6", "7", "8", "9"):
        return rank
    return None


def _blackjack_counts(events: list[GameEventRead]) -> tuple[int, int, int, int]:
    counts: Counter[BlackjackOutcomeKind] = Counter()
    for e in events:
        assert isinstance(e.outcome, BlackjackOutcome)
        counts[e.outcome.outcome] += 1
    return (
        sum(counts[outcome] for outcome in _BJ_WIN_OUTCOMES),
        sum(counts[outcome] for outcome in _BJ_LOSS_OUTCOMES),
        counts["push"],
        counts["blackjack"],
    )


def _blackjack_slice(key: str, label: str, events: list[GameEventRead]) -> BlackjackSlice:
    wins, losses, pushes, _ = _blackjack_counts(events)
    wagered = sum(e.wager_credits for e in events)
    returned = sum(e.payout_tokens for e in events)
    net = returned - wagered
    return BlackjackSlice(
        key=key,
        label=label,
        count=len(events),
        wins=wins,
        losses=losses,
        pushes=pushes,
        wagered=wagered,
        returned=returned,
        net=net,
        rtp=(returned / wagered) if wagered > 0 else None,
        ev_per_credit=(net / wagered) if wagered > 0 else None,
    )


def _blackjack_summary(events: list[GameEventRead]) -> BlackjackSummary:
    wins, losses, pushes, blackjacks = _blackjack_counts(events)
    count = len(events)
    decided = wins + losses
    return BlackjackSummary(
        count=count,
        wins=wins,
        losses=losses,
        pushes=pushes,
        win_rate_excl_push=(wins / decided) if decided > 0 else None,
        blackjack_rate=(blackjacks / count) if count > 0 else None,
    )


def _blackjack_outcome_freq(events: list[GameEventRead]) -> list[BlackjackOutcomeFreq]:
    total = len(events)
    by_key: dict[str, list[GameEventRead]] = {key: [] for key, _ in _BLACKJACK_BUCKETS}
    for e in events:
        assert isinstance(e.outcome, BlackjackOutcome)
        key = e.outcome.outcome
        if key in by_key:
            by_key[key].append(e)
    return [
        BlackjackOutcomeFreq(
            key=key,
            label=label,
            count=len(by_key[key]),
            freq=(len(by_key[key]) / total) if total > 0 else 0.0,
            avg_wager=(sum(e.wager_credits for e in by_key[key]) / len(by_key[key])) if by_key[key] else 0.0,
        )
        for key, label in _BLACKJACK_BUCKETS
    ]


def _blackjack_upcard_slices(events: list[GameEventRead]) -> list[BlackjackSlice]:
    by_key: dict[str, list[GameEventRead]] = {key: [] for key, _ in _BJ_UPCARD_BUCKETS}
    for e in events:
        assert isinstance(e.outcome, BlackjackOutcome)
        key = _bj_upcard_key(e.outcome)
        if key is not None:
            by_key[key].append(e)
    return [_blackjack_slice(key, label, by_key[key]) for key, label in _BJ_UPCARD_BUCKETS]


def _blackjack_doubled_slices(events: list[GameEventRead]) -> list[BlackjackSlice]:
    def _doubled(e: GameEventRead) -> bool:
        assert isinstance(e.outcome, BlackjackOutcome)
        return e.outcome.doubled

    doubled = [e for e in events if _doubled(e)]
    not_doubled = [e for e in events if not _doubled(e)]
    return [
        _blackjack_slice("doubled", "Doubled", doubled),
        _blackjack_slice("not_doubled", "Not doubled", not_doubled),
    ]


def _blackjack_stats(events: list[GameEventRead]) -> BlackjackStats:
    return BlackjackStats(
        summary=_blackjack_summary(events),
        outcome_freq=_blackjack_outcome_freq(events),
        by_dealer_upcard=_blackjack_upcard_slices(events),
        by_doubled=_blackjack_doubled_slices(events),
    )


def aggregate_games(events: list[GameEventRead]) -> list[GameStats]:
    theoretical = theoretical_bucket_rtp()
    blackjack_events = [e for e in events if e.game == "blackjack"]
    return [
        _aggregate_game(events, "roulette", _ROULETTE_BUCKETS, _roulette_bucket_key, theoretical),
        _aggregate_game(events, "blackjack", _BLACKJACK_BUCKETS, _blackjack_bucket_key, theoretical).model_copy(
            update={"blackjack": _blackjack_stats(blackjack_events)}
        ),
        _aggregate_game(events, "slots", _SLOTS_BUCKETS, _slots_bucket_key, theoretical),
    ]
