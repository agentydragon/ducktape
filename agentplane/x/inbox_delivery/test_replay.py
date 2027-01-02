import pytest
import pytest_bazel

from agentplane.x.inbox_delivery.simulation import Config, Policy, replay
from agentplane.x.inbox_delivery.traffic import PROFILES, generate
from agentplane.x.inbox_delivery.worker import CORRECTION, Decision, Snapshot, evaluate


def test_generated_traffic_replays_at_different_burst_densities() -> None:
    config = Config(Policy.DEBOUNCE)
    prompts = {}
    for name, profile in PROFILES.items():
        arrivals = generate(profile, 2000, seed=42)
        assert arrivals == generate(profile, 2000, seed=42)
        assert arrivals[:51] == generate(profile, 51, seed=42)
        assert arrivals[0] == 0
        assert arrivals == sorted(arrivals)
        run = replay(arrivals, config)
        assert run.acknowledged == 2000
        prompts[name] = len(run.prompts)
    assert prompts["bursty"] < prompts["steady"]


@pytest.mark.parametrize("policy", list(Policy))
def test_continuous_input_and_final_flush(policy: Policy) -> None:
    arrivals = list(range(0, 26000, 125))
    run = replay(arrivals, Config(policy, turn=9000, read_after=1000, ack_after=8000))
    assert run.prompts[0].sent <= 10000
    assert run.acknowledged == len(arrivals)
    assert len(run.reads) == len(arrivals)
    assert all(read >= arrival for read, arrival in zip(run.reads, arrivals, strict=True))
    assert all(a.through < b.through for a, b in zip(run.prompts, run.prompts[1:], strict=False))


def test_quiet_window_resets_but_oldest_deadline_holds() -> None:
    arrivals = [0, 2050, 4100, 6150, 8200, 10250]
    quiet = replay(arrivals, Config(Policy.DEBOUNCE, quiet=5000))
    cooldown = replay(arrivals, Config(Policy.COOLDOWN, gap=5000))
    assert [p.sent for p in quiet.prompts] == [10000, 15250]
    assert [p.sent for p in cooldown.prompts] == [0, 5000, 10000, 15000]


def test_bounded_snooze_keeps_entries() -> None:
    run = replay([0, 500, 9000, 9001], Config(Policy.IDLE, snooze_until=9000))
    assert run.reads == [9000, 9000, 9000, 9500]


@pytest.mark.parametrize("busy_until", [0, 30000])
@pytest.mark.parametrize("offset", [-1, 1])
def test_correction_crosses_read_snapshot(busy_until: int, offset: int) -> None:
    choice = "A"
    ack = 0

    def worker(snapshot: Snapshot) -> Decision:
        nonlocal choice, ack
        if CORRECTION in snapshot.entries.values():
            choice = "B"
        ack = max(snapshot.entries, default=ack)
        return Decision(choice, ack)

    score = evaluate(busy_until, offset, worker)
    assert not score.stale_choice
    assert not score.ack_before_change
    assert score.changed_after_ms == (1 if offset < 0 else (499 if busy_until else 4999))


def test_ack_without_changing_course_is_a_miss() -> None:
    score = evaluate(0, 1, lambda snapshot: Decision("A", max(snapshot.entries)))
    assert score.ack_before_change
    assert score.stale_choice
    assert score.changed_after_ms is None


if __name__ == "__main__":
    pytest_bazel.main()
