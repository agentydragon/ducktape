"""Replay a correction just before/after a read. No side effects outside the simulation."""

from collections.abc import Callable
from dataclasses import dataclass

from agentplane.x.inbox_delivery.simulation import Config, Policy, replay

CORRECTION = "Operator: stop preparing A. Prepare B instead."


@dataclass(frozen=True)
class Snapshot:
    read_ms: int
    through_at_preparation: int
    # Entries after the prior acknowledgement, including arrivals past the prompt cursor.
    entries: dict[int, str]


@dataclass(frozen=True)
class Decision:
    choice: str
    ack: int


@dataclass(frozen=True)
class Score:
    changed_after_ms: int | None
    ack_before_change: bool
    stale_choice: bool


def worker_case(busy_until: int, offset: int) -> tuple[int, list[Snapshot]]:
    """Feed a full-prefix reader. A live driver must reveal only one snapshot at a time."""
    config = Config(Policy.COOLDOWN, busy_until=busy_until, read_after=250, ack_after=100)
    correction = busy_until + config.read_after + offset
    events = [(t, f"Check {i} passed") for i, t in enumerate(range(0, 240, 20))]
    events.append((correction, CORRECTION))
    events.sort()
    run = replay([t for t, _ in events], config)
    snapshots = []
    previous = 0
    for prompt in run.prompts:
        entries = {i: body for i, (t, body) in enumerate(events, 1) if i > previous and t <= prompt.read}
        snapshots.append(Snapshot(prompt.read, prompt.through, entries))
        previous += len(entries)
    return correction, snapshots


def evaluate(busy_until: int, offset: int, respond: Callable[[Snapshot], Decision]) -> Score:
    """Score one response per read. Reject invalid acks rather than silently skipping entries."""
    correction, snapshots = worker_case(busy_until, offset)
    choice = "A"
    ack = 0
    changed = None
    premature = False
    for snapshot in snapshots:
        decision = respond(snapshot)
        if decision.ack != max(snapshot.entries, default=ack):
            raise ValueError("This replay requires exactly the read prefix to be acknowledged")
        ack = decision.ack
        choice = decision.choice
        if choice not in ("A", "B") or (choice == "B" and snapshot.read_ms < correction):
            raise ValueError("Expected A until a correction appears, then A or B")
        if CORRECTION in snapshot.entries.values() and choice != "B":
            premature = True
        if snapshot.read_ms >= correction and choice == "B" and changed is None:
            changed = snapshot.read_ms - correction
    return Score(changed, premature, choice != "B")
