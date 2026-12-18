from __future__ import annotations

from collections import Counter
from collections.abc import Iterator
from typing import TYPE_CHECKING, Any

import boto3
import pytest
import pytest_bazel
from moto import mock_aws

from llm_archive.object_store import ObjectStore, RateLimiter

if TYPE_CHECKING:
    from types_boto3_s3.client import S3Client

RATE = 1000
BUCKET = "test-raw-events"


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
def limiter(clock: FakeClock) -> RateLimiter:
    return RateLimiter(per_second=RATE, clock=clock.time, sleep=clock.sleep)


def test_holds_amounts_to_the_rate_after_a_one_second_burst(clock: FakeClock, limiter: RateLimiter) -> None:
    # The second acquire overdraws the bucket by more than its capacity.
    for amount in (RATE // 2, 3 * RATE, RATE // 2):
        limiter.acquire(amount)
    assert clock.slept == pytest.approx(3.0)


def test_idle_time_refills_at_most_one_second(clock: FakeClock, limiter: RateLimiter) -> None:
    clock.now += 10
    limiter.acquire(3 * RATE)
    assert clock.slept == pytest.approx(2.0)


@pytest.fixture
def s3(monkeypatch: pytest.MonkeyPatch) -> Iterator[S3Client]:
    monkeypatch.setenv("AWS_ACCESS_KEY_ID", "test-access-key")
    monkeypatch.setenv("AWS_SECRET_ACCESS_KEY", "test-secret-key")
    with mock_aws():
        client = boto3.client("s3", region_name="us-east-1")
        client.create_bucket(Bucket=BUCKET)
        yield client


def test_reads_bodies_in_listing_order_with_one_get_each(s3: S3Client) -> None:
    # More objects than read-ahead slots, of distinct sizes, so out-of-order completion would show.
    bodies = {f"events/{i:02d}.json": bytes([i]) * (100 + 1000 * (i % 5)) for i in range(40)}
    for key, body in bodies.items():
        s3.put_object(Bucket=BUCKET, Key=key, Body=body)
    store = ObjectStore(client=s3, bucket=BUCKET, max_read_bytes_per_second=1 << 40, get_limiter=None)
    listed = store.objects("events/")
    calls: Counter[str] = Counter()

    def count(event_name: str, **kwargs: Any) -> None:
        calls[event_name.removeprefix("before-call.s3.")] += 1

    s3.meta.events.register("before-call.s3", count)

    assert list(store.read_in_order(listed)) == [bodies[obj.key] for obj in listed]
    # The listing already gave size and ETag, so no HeadObject.
    assert calls == {"GetObject": len(bodies)}


if __name__ == "__main__":
    pytest_bazel.main()
