import base64
import hashlib
import json
from datetime import UTC, date, datetime, timedelta

import httpx
import pytest
import pytest_bazel

from dashboard.aiquota.clickhouse import ClickHouseSnapshotSink, schema_statements
from dashboard.aiquota.collector import BackgroundCollector, CollectorMetrics, HistoryCollector
from dashboard.aiquota.models import (
    AllQuotas,
    FetchSuccess,
    HistoryObservation,
    HistorySnapshot,
    ProviderFetch,
    ProviderQuota,
    QuotaSnapshot,
    QuotaWindow,
    RawUpstreamResponse,
    ResetCredit,
    ResetCreditsObservation,
    TokenActivityDay,
    TokenActivityObservation,
    UsageAttributionObservation,
    UsageBreakdownObservation,
    UsageBreakdownRow,
)

if __name__ == "__main__":
    pytest_bazel.main()


def _snapshot() -> QuotaSnapshot:
    observed_at = datetime(2026, 8, 22, 1, 0, tzinfo=UTC)
    raw_bytes = b'{"five_hour":{"utilization":45.0}}\n'
    return QuotaSnapshot(
        quotas=AllQuotas(
            fetched_at=observed_at,
            providers=[
                ProviderQuota(
                    provider="claude",
                    last_output=ProviderFetch(
                        fetched_at=observed_at,
                        result=FetchSuccess(
                            windows=[
                                QuotaWindow(
                                    used_percent=45.0,
                                    reset_seconds=3600,
                                    window_seconds=5 * 3600,
                                    reset_at=observed_at + timedelta(hours=1),
                                )
                            ]
                        ),
                    ),
                )
            ],
        ),
        raw_responses={
            "claude": RawUpstreamResponse(
                status_code=200,
                content_type="application/json",
                body={"five_hour": {"utilization": 45.0}},
                body_base64=base64.b64encode(raw_bytes).decode(),
                body_sha256="82c2c21a2c01aff1604fa70e5efc172054c0aafa9f53c9387c20dc133789ae09",
                body_size_bytes=len(raw_bytes),
            )
        },
    )


async def test_clickhouse_sink_batches_raw_and_typed_rows() -> None:
    requests: list[httpx.Request] = []
    sink = _mock_sink(requests)

    assert await sink.write(_snapshot()) == 2
    assert len(requests) == 1
    raw_query = requests[0].url.params["query"]
    assert raw_query == "INSERT INTO aiquota.raw_http_observations FORMAT JSONEachRow"
    assert requests[0].url.params["async_insert_deduplicate"] == "1"
    assert requests[0].url.params["insert_deduplication_token"]
    raw_row = json.loads(requests[0].content)
    assert base64.b64decode(raw_row["raw_body_base64"]) == b'{"five_hour":{"utilization":45.0}}\n'
    assert raw_row["raw_body_size_bytes"] == 35
    assert raw_row["normalized_body"]
    assert raw_row["quota_windows"] == [
        {
            "window_name": "",
            "used_percent": 45.0,
            "remaining_percent": 55.0,
            "reset_at": "2026-08-22T02:00:00+00:00",
            "reset_seconds": 3600,
            "window_seconds": 18000,
            "extra_spend_enabled": None,
            "extra_spend_limit_usd": None,
            "extra_spend_used_usd": None,
            "extra_spend_utilization": None,
        }
    ]


async def test_background_collector_seeds_cache_then_forces_refresh() -> None:
    class Fetcher:
        def __init__(self) -> None:
            self.force_refreshes: list[bool] = []

        async def fetch(self, force_refresh: bool = False) -> QuotaSnapshot:
            self.force_refreshes.append(force_refresh)
            return _snapshot()

    class Sink:
        snapshot: QuotaSnapshot | None = None

        async def write(self, snapshot: QuotaSnapshot) -> int:
            self.snapshot = snapshot
            return 2

    fetcher = Fetcher()
    sink = Sink()
    metrics = CollectorMetrics()
    collector = BackgroundCollector(fetcher, sink, interval=timedelta(minutes=5), metrics=metrics)

    await collector.poll_once()
    assert fetcher.force_refreshes == [False]

    await collector.poll_once()
    assert fetcher.force_refreshes == [False, True]
    assert sink.snapshot is not None
    assert collector.has_persisted is True
    rendered = metrics.registry.collect()
    assert any(metric.name == "aiquota_collector_ready" for metric in rendered)


_PROFILE_BYTES = b'{"stats":{"daily_usage_buckets":[{"start_date":"2026-08-21","tokens":12}]}}'


def _history_snapshot() -> HistorySnapshot:
    observed_at = datetime(2026, 8, 22, 1, 0, tzinfo=UTC)
    return HistorySnapshot(
        fetched_at=observed_at,
        observations=[
            HistoryObservation(
                provider="codex",
                observed_at=observed_at,
                payload=TokenActivityObservation(days=[TokenActivityDay(start_date=date(2026, 8, 21), tokens=12)]),
            ),
            HistoryObservation(
                provider="codex",
                observed_at=observed_at,
                payload=ResetCreditsObservation(
                    credits=[
                        ResetCredit(
                            credit_id="credit_a",
                            reset_type="five_hour",
                            status="consumed",
                            granted_at=datetime(2026, 8, 20, 9, 0, tzinfo=UTC),
                        )
                    ]
                ),
            ),
        ],
        raw_responses={
            "codex_token_activity": RawUpstreamResponse(
                status_code=200,
                content_type="application/json",
                body=json.loads(_PROFILE_BYTES),
                body_base64=base64.b64encode(_PROFILE_BYTES).decode(),
                body_sha256=hashlib.sha256(_PROFILE_BYTES).hexdigest(),
                body_size_bytes=len(_PROFILE_BYTES),
            )
        },
    )


def _mock_sink(
    requests: list[httpx.Request], *, status_code: int = 200, text: str | None = None
) -> ClickHouseSnapshotSink:
    async def handler(request: httpx.Request) -> httpx.Response:
        requests.append(request)
        return httpx.Response(status_code, text=text, request=request)

    return ClickHouseSnapshotSink(
        url="http://clickhouse:8123",
        username="aiquota_ingest",
        password="secret",
        transport=httpx.MockTransport(handler),
        prepare_schema=False,
    )


async def test_history_rows_carry_typed_payloads_and_their_own_raw_body() -> None:
    requests: list[httpx.Request] = []

    assert await _mock_sink(requests).write_history(_history_snapshot()) == 2

    assert len(requests) == 1
    activity, credits = (json.loads(line) for line in requests[0].content.splitlines())
    assert activity["source"] == "codex"
    assert activity["quota_windows"] == []
    assert activity["token_activity"] == [{"start_date": "2026-08-21", "tokens": 12}]
    assert activity["reset_credits"] == []
    # Each endpoint's body is looked up under its own capture key, so the
    # profile response is not overwritten by the reset-credit response.
    assert base64.b64decode(activity["raw_body_base64"]) == _PROFILE_BYTES
    assert credits["token_activity"] == []
    assert credits["reset_credits"] == [
        {
            "credit_id": "credit_a",
            "reset_type": "five_hour",
            "status": "consumed",
            "granted_at": "2026-08-20T09:00:00+00:00",
            "expires_at": None,
        }
    ]
    assert activity["event_id"] != credits["event_id"]


async def test_history_write_without_observations_makes_no_request() -> None:
    requests: list[httpx.Request] = []
    empty = HistorySnapshot(observations=[], fetched_at=datetime(2026, 8, 22, 1, 0, tzinfo=UTC), raw_responses={})

    assert await _mock_sink(requests).write_history(empty) == 0
    assert requests == []


async def test_usage_breakdown_keeps_raw_response_and_missing_counts() -> None:
    requests: list[httpx.Request] = []
    now = datetime(2026, 8, 26, tzinfo=UTC)
    raw = b'{"group_by":"day","data":[]}'
    snapshot = HistorySnapshot(
        fetched_at=now,
        observations=[
            HistoryObservation(
                provider="codex",
                account_id="account-a",
                observed_at=now,
                payload=UsageBreakdownObservation(
                    balance_unit="credits",
                    rows=[
                        UsageBreakdownRow(
                            date=date(2026, 8, 25),
                            dimension="total",
                            cached_text_input_tokens=123,
                            uncached_text_input_tokens=0,
                            text_output_tokens=4,
                        ),
                        UsageBreakdownRow(date=date(2026, 8, 25), dimension="model", name="model-a", credits=0.5),
                    ],
                ),
            )
        ],
        raw_responses={
            "codex_usage_breakdown:account-a": RawUpstreamResponse(
                status_code=200, body_base64=base64.b64encode(raw).decode()
            )
        },
    )
    assert await _mock_sink(requests).write_history(snapshot) == 1
    row = json.loads(requests[0].content)
    assert row["account_id"] == "account-a"
    assert base64.b64decode(row["raw_body_base64"]) == raw
    total, model = row["usage_breakdown"]
    assert (total["date"], total["balance_unit"], total["uncached_text_input_tokens"]) == ("2026-08-25", "credits", 0)
    assert (model["dimension"], model["name"], model["credits"], model["cached_text_input_tokens"]) == (
        "model",
        "model-a",
        0.5,
        None,
    )


async def test_usage_attribution_retains_units_and_dimensions() -> None:
    requests: list[httpx.Request] = []
    now = datetime(2026, 8, 26, tzinfo=UTC)
    snapshot = HistorySnapshot(
        fetched_at=now,
        observations=[
            HistoryObservation(
                provider="codex",
                account_id="account-a",
                observed_at=now,
                payload=UsageAttributionObservation(
                    rows=[
                        UsageBreakdownRow(
                            date=date(2026, 8, 25),
                            dimension="attribution",
                            name="model-a",
                            unit="percent",
                            value=12.5,
                            surface="cli",
                            thread_source="local",
                            turn_trigger="user",
                        )
                    ]
                ),
            )
        ],
        raw_responses={"codex_usage_attribution:account-a": RawUpstreamResponse(status_code=200, body={})},
    )
    assert await _mock_sink(requests).write_history(snapshot) == 1
    [row] = json.loads(requests[0].content)["usage_breakdown"]
    assert (row["report"], row["unit"], row["value"], row["credits"]) == ("usage_attribution", "percent", 12.5, None)
    assert (row["surface"], row["thread_source"], row["turn_trigger"]) == ("cli", "local", "user")


async def test_history_collector_records_failures_without_raising() -> None:
    class Fetcher:
        async def fetch_history(self) -> HistorySnapshot:
            raise httpx.ConnectError("clickhouse down")

    class Sink:
        async def write_history(self, snapshot: HistorySnapshot) -> int:
            raise AssertionError("must not write after a failed fetch")

    metrics = CollectorMetrics()
    await HistoryCollector(Fetcher(), Sink(), interval=timedelta(hours=1), metrics=metrics).poll_once()

    samples = {
        (sample.name, sample.labels.get("result")): sample.value
        for metric in metrics.registry.collect()
        for sample in metric.samples
    }
    assert samples[("aiquota_history_poll_total", "error")] == 1
    assert ("aiquota_history_poll_total", "success") not in samples


async def test_apply_schema_posts_each_idempotent_statement_alone() -> None:
    requests: list[httpx.Request] = []

    await _mock_sink(requests).apply_schema()

    assert len(requests) > 1
    for request in requests:
        assert request.headers["authorization"] == "Basic " + base64.b64encode(b"aiquota_ingest:secret").decode()
        body = request.content.decode()
        # The HTTP interface refuses a body holding several statements, and the schema runs at
        # every start, so each statement must be a no-op the second time.
        assert ";" not in body
        assert "IF NOT EXISTS" in body or " MODIFY QUERY" in body


async def test_apply_schema_failure_carries_the_explanation_clickhouse_gives() -> None:
    explanation = "Code: 497. DB::Exception: aiquota_ingest: Not enough privileges."
    requests: list[httpx.Request] = []
    sink = _mock_sink(requests, status_code=403, text=explanation)

    with pytest.raises(httpx.HTTPStatusError) as raised:
        await sink.apply_schema()

    assert raised.value.response.status_code == 403
    assert explanation in str(raised.value)
    assert len(requests) == 1


async def test_write_retries_failed_schema_and_prepares_it_only_once() -> None:
    requests: list[httpx.Request] = []

    async def handler(request: httpx.Request) -> httpx.Response:
        requests.append(request)
        return httpx.Response(503 if len(requests) == 1 else 200, request=request)

    sink = ClickHouseSnapshotSink(
        url="http://clickhouse.test:8123",
        username="test-user",
        password="example-secret",
        transport=httpx.MockTransport(handler),
    )
    with pytest.raises(httpx.HTTPStatusError):
        await sink.write(_snapshot())
    assert not requests[0].url.params
    assert len(requests) == 1
    assert await sink.write(_snapshot()) == 2
    assert requests[1].content == requests[0].content
    before = len(requests)
    assert await sink.write_history(_history_snapshot()) == 2
    assert len(requests) == before + 1
    assert requests[-1].url.params["query"].startswith("INSERT")


def test_schema_statements_drop_comments_and_the_remainder_after_the_last_semicolon() -> None:
    sql = "-- a; b\nCREATE TABLE t (x UInt8);\n\nALTER TABLE t ADD COLUMN y UInt8;\n-- end\n"

    assert schema_statements(sql) == ["CREATE TABLE t (x UInt8)", "ALTER TABLE t ADD COLUMN y UInt8"]


async def test_clickhouse_keeps_same_provider_accounts_separate() -> None:
    snapshot = _snapshot()
    original = snapshot.quotas.providers[0]
    snapshot.quotas.providers = [
        original.model_copy(update={"account_id": "a"}),
        original.model_copy(update={"account_id": "b"}),
    ]
    raw = snapshot.raw_responses.pop("claude")
    snapshot.raw_responses.update({"claude:a": raw, "claude:b": raw})
    requests: list[httpx.Request] = []
    await _mock_sink(requests).write(snapshot)
    rows = [json.loads(line) for line in requests[0].content.splitlines()]
    assert [row["account_id"] for row in rows] == ["a", "b"]
    assert rows[0]["event_id"] != rows[1]["event_id"]
    assert all(row["raw_body_size_bytes"] == 35 for row in rows)
