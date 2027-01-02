"""One mailbox, one serial worker, time in integer milliseconds. No wall clock or model."""

from dataclasses import dataclass, field
from enum import StrEnum
from heapq import heappop, heappush


class Policy(StrEnum):
    DEBOUNCE = "debounce"
    ACK = "ack"
    COOLDOWN = "cooldown"
    BURST = "burst"
    FINISH = "finish"
    IDLE = "idle"
    BUDGET = "budget"


@dataclass(frozen=True)
class Config:
    policy: Policy
    gap: int = 5000
    silence: int = 10000
    early_budget: int = 30000
    turn: int = 500
    read_after: int = 0
    ack_after: int = 0  # Relative to read.
    busy_until: int = 0  # Existing work before the first notice.
    snooze_until: int = 0
    quiet: int = 2000
    max_wait: int = 10000

    def __post_init__(self) -> None:
        if min(self.gap, self.silence, self.early_budget, self.turn, self.max_wait) <= 0:
            raise ValueError("Intervals must be positive")
        if min(self.read_after, self.ack_after, self.busy_until, self.snooze_until, self.quiet) < 0:
            raise ValueError("Negative time")
        if self.read_after + self.ack_after > self.turn:
            raise ValueError("Read and acknowledgement must fit within a turn")


@dataclass(frozen=True)
class Prompt:
    sent: int
    through: int
    start: int  # Serial worker can take the prompt.
    read: int


@dataclass
class Run:
    prompts: list[Prompt] = field(default_factory=list)
    # One timestamp per entry, in cursor order.
    reads: list[int] = field(default_factory=list)
    empty_reads: int = 0
    acknowledged: int = 0


def replay(arrivals: list[int], config: Config) -> Run:
    """Admit immediately. Model a read through the current tail, then ack its snapshot."""
    if arrivals != sorted(arrivals) or (arrivals and arrivals[0] < 0):
        raise ValueError("Expected ordered, nonnegative arrival times")
    run = Run()
    tail = covered = 0
    busy_until = config.busy_until
    early_available = 0
    # Simultaneous entries precede reads; ack precedes scheduling. A timer has no payload.
    events: list[tuple[int, str, int]] = [(t, "append", 0) for t in arrivals]
    if busy_until:
        heappush(events, (busy_until, "finish", 0))
    while events:
        now = events[0][0]
        while events and events[0][0] == now:
            _, kind, cursor = heappop(events)
            if kind == "append":
                tail += 1
            elif kind == "read":
                if tail == run.acknowledged:
                    run.empty_reads += 1
                run.reads.extend([now] * (tail - len(run.reads)))
                heappush(events, (now + config.ack_after, "ack", tail))
            elif kind == "ack":
                run.acknowledged = cursor

        first = max(covered, run.acknowledged)
        if first == tail:
            continue
        oldest = arrivals[first]
        newest = arrivals[tail - 1]
        due = max(oldest, run.prompts[-1].sent + config.gap) if run.prompts else oldest
        cap = oldest + config.max_wait
        debounce = min(newest + config.quiet, cap)
        if config.policy in (Policy.DEBOUNCE, Policy.ACK):
            due = debounce
            if config.policy == Policy.ACK and run.acknowledged < covered:
                due = cap
        elif config.policy == Policy.BURST:
            # Only the first entry after silence gets the immediate wake.
            after_silence = first == 0 or oldest - arrivals[first - 1] >= config.silence
            due = oldest if after_silence else max(due, debounce)

        due = max(due, config.snooze_until)
        if now < due:
            idle = now >= busy_until
            early = (
                (config.policy == Policy.FINISH and now == busy_until)
                or (config.policy == Policy.IDLE and idle)
                or (config.policy == Policy.BUDGET and idle and now >= early_available)
            )
            if now < config.snooze_until or not early:
                heappush(events, (due, "timer", 0))
                continue
            early_available = now + config.early_budget

        covered = tail
        start = max(now, busy_until)
        read = start + config.read_after
        run.prompts.append(Prompt(now, covered, start, read))
        heappush(events, (read, "read", 0))
        busy_until = start + config.turn
        heappush(events, (busy_until, "finish", 0))

    return run
