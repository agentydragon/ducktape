from __future__ import annotations

import pytest
import pytest_bazel

from llm_archive.object_store import ByteRateLimiter

RATE = 1000


class FakeClock:
    def __init__(self) -> None:
        self.now = 0.0
        self.slept = 0.0

    def time(self) -> float:
        return self.now

    def sleep(self, seconds: float) -> None:
        self.slept += seconds
        self.now += seconds


@pytest.fixture
def clock() -> FakeClock:
    return FakeClock()


@pytest.fixture
def limiter(clock: FakeClock) -> ByteRateLimiter:
    return ByteRateLimiter(bytes_per_second=RATE, clock=clock.time, sleep=clock.sleep)


def test_holds_reads_to_the_rate_after_a_one_second_burst(clock: FakeClock, limiter: ByteRateLimiter) -> None:
    # The second acquire overdraws the bucket by more than its capacity.
    for size in (RATE // 2, 3 * RATE, RATE // 2):
        limiter.acquire(size)
    assert clock.slept == pytest.approx(3.0)


def test_idle_time_refills_at_most_one_second(clock: FakeClock, limiter: ByteRateLimiter) -> None:
    clock.now += 10
    limiter.acquire(3 * RATE)
    assert clock.slept == pytest.approx(2.0)


if __name__ == "__main__":
    pytest_bazel.main()
