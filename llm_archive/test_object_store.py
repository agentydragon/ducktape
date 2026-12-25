from __future__ import annotations

import io
from collections import Counter
from collections.abc import Callable, Iterator
from typing import TYPE_CHECKING, Any
from urllib.parse import urlsplit

import boto3
import pytest
import pytest_bazel
from botocore.awsrequest import AWSRequest, AWSResponse
from botocore.config import Config
from botocore.exceptions import ClientError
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
        # No botocore retries, so each injected failure reaches the code under test.
        client = boto3.client("s3", region_name="us-east-1", config=Config(retries={"total_max_attempts": 1}))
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


class _RawBody(io.BytesIO):
    """Stands in for urllib3's response: botocore reads error bodies through `stream()`."""

    def stream(self, **kwargs: Any) -> Iterator[bytes]:
        yield self.getvalue()


def _server_error(request: AWSRequest, body: bytes) -> AWSResponse:
    error = b"<Error><Code>InternalError</Code><Message>volume not found</Message></Error>"
    return AWSResponse(request.url, 500, {"Content-Type": "application/xml"}, _RawBody(error))


def _cut_off(request: AWSRequest, body: bytes) -> AWSResponse:
    # Declares the whole body but sends half: the IncompleteRead SeaweedFS produced on 2026-12-19.
    headers = {"Content-Length": str(len(body)), "ETag": '"0"', "Content-Type": "application/octet-stream"}
    return AWSResponse(request.url, 200, headers, _RawBody(body[: len(body) // 2]))


def _forbidden(request: AWSRequest, body: bytes) -> AWSResponse:
    error = b"<Error><Code>AccessDenied</Code><Message>denied</Message></Error>"
    return AWSResponse(request.url, 403, {"Content-Type": "application/xml"}, _RawBody(error))


Failure = Callable[[AWSRequest, bytes], AWSResponse]


def _fail_gets(s3: S3Client, *, key: str, body: bytes, failure: Failure, times: int) -> Counter[str]:
    """Answer the first `times` GETs of `key` with `failure`; count GETs per key."""
    gets: Counter[str] = Counter()

    def respond(request: AWSRequest, **kwargs: Any) -> AWSResponse | None:
        requested = urlsplit(request.url).path.removeprefix("/")
        gets[requested] += 1
        return failure(request, body) if requested == key and gets[requested] <= times else None

    # Ahead of moto's own before-send handler, which would answer first.
    s3.meta.events.register_first("before-send.s3.GetObject", respond)
    return gets


@pytest.fixture
def flaky_object(s3: S3Client) -> tuple[ObjectStore, FakeClock, dict[str, bytes]]:
    bodies = {f"events/{i:02d}.json": bytes([i]) * 4000 for i in range(20)}
    for key, body in bodies.items():
        s3.put_object(Bucket=BUCKET, Key=key, Body=body)
    clock = FakeClock()
    store = ObjectStore(
        client=s3, bucket=BUCKET, max_read_bytes_per_second=1 << 40, get_limiter=None, sleep=clock.sleep
    )
    return store, clock, bodies


FLAKY_KEY = "events/03.json"


@pytest.mark.parametrize(
    ("failure", "times"),
    [
        (_server_error, 3),
        # s3transfer rereads a cut-off body 5 times itself; the 6th failure reaches the store's retry.
        (_cut_off, 6),
    ],
)
def test_rereads_an_object_after_transient_failures(
    s3: S3Client, flaky_object: tuple[ObjectStore, FakeClock, dict[str, bytes]], failure: Failure, times: int
) -> None:
    store, clock, bodies = flaky_object
    gets = _fail_gets(s3, key=FLAKY_KEY, body=bodies[FLAKY_KEY], failure=failure, times=times)
    listed = store.objects("events/")

    assert list(store.read_in_order(listed)) == [bodies[obj.key] for obj in listed]
    assert gets[FLAKY_KEY] == times + 1
    assert clock.slept > 0


def test_gives_up_after_persistent_server_errors(
    s3: S3Client, flaky_object: tuple[ObjectStore, FakeClock, dict[str, bytes]]
) -> None:
    store, _, bodies = flaky_object
    gets = _fail_gets(s3, key=FLAKY_KEY, body=bodies[FLAKY_KEY], failure=_server_error, times=1000)

    with pytest.raises(ClientError, match="InternalError"):
        list(store.read_in_order(store.objects("events/")))
    assert 1 < gets[FLAKY_KEY] < 1000


def test_does_not_retry_client_errors(
    s3: S3Client, flaky_object: tuple[ObjectStore, FakeClock, dict[str, bytes]]
) -> None:
    store, clock, bodies = flaky_object
    gets = _fail_gets(s3, key=FLAKY_KEY, body=bodies[FLAKY_KEY], failure=_forbidden, times=1000)

    with pytest.raises(ClientError, match="AccessDenied"):
        list(store.read_in_order(store.objects("events/")))
    assert gets[FLAKY_KEY] == 1
    assert clock.slept == 0


if __name__ == "__main__":
    pytest_bazel.main()
