import gzip
import sys
from datetime import UTC, datetime, timedelta
from pathlib import Path

import pytest
import pytest_bazel

from x.ai_sub_value.langfuse_usage_extract import (
    aggregate_records,
    hourly_bucket,
    main,
    normalize_row,
    resolve_provider,
    write_checkpoint,
)


def usage_row(raw_usage: dict[str, int], **overrides: object) -> dict[str, object]:
    row: dict[str, object] = {
        "raw_usage_sums": raw_usage,
        "raw_provided_usage_sums": {},
        "input_known_requests": 1,
        "cache_read_known_requests": 1,
        "cache_write_known_requests": 1,
        "output_known_requests": 1,
        "reasoning_known_requests": 1,
        "total_known_requests": 1,
        "input_positive_cache_requests": 1,
        "input_total_inclusive_requests": 0,
        "input_total_exclusive_requests": 0,
        "input_total_algebra_unknown_requests": 0,
        "input_cache_unreported_requests": 0,
        "reasoning_positive_requests": 0,
        "reasoning_total_additive_requests": 0,
        "reasoning_total_subset_requests": 0,
        "reasoning_total_algebra_unknown_requests": 0,
        "gen_ai_input_attr_sum": 0,
        "gen_ai_output_attr_sum": 0,
        "gen_ai_total_attr_sum": 0,
        "gen_ai_cache_read_attr_sum": 0,
        "gen_ai_cache_write_attr_sum": 0,
        "llm_prompt_attr_sum": 0,
        "llm_completion_attr_sum": 0,
        "llm_reasoning_attr_sum": 0,
        "llm_cache_read_attr_sum": 0,
        "no_explicit_id_requests": 1,
        "distinct_provider_response_ids": 0,
        "distinct_litellm_call_ids_without_response_id": 0,
        "span_events_before_id_dedup": 1,
        "provider": "unknown",
        "payment_lane": "unknown_route_scope",
        "model": "gemini-3.5-flash-lite",
    }
    row.update(overrides)
    return row


def test_input_cache_inclusivity_uses_per_call_total_algebra() -> None:
    inclusive = usage_row(
        {"input": 100, "input_cached_tokens": 40, "output": 20, "total": 120}, input_total_inclusive_requests=1
    )
    exclusive = usage_row(
        {"input": 100, "input_cached_tokens": 40, "output": 20, "total": 160}, input_total_exclusive_requests=1
    )

    assert normalize_row(inclusive)["uncached_input_tokens"] == 60
    assert normalize_row(exclusive)["uncached_input_tokens"] == 100


def test_reasoning_subset_is_not_added_to_output() -> None:
    row = usage_row(
        {"input": 100, "input_cached_tokens": 40, "output": 20, "completion_details.reasoning": 10, "total": 120},
        input_total_inclusive_requests=1,
        reasoning_positive_requests=1,
        reasoning_total_subset_requests=1,
    )

    normalized = normalize_row(row)

    assert normalized["output_tokens"] == 20
    assert normalized["reasoning_output_tokens"] == 10
    assert normalized["total_reconciliation_delta"] == 0


def test_rollup_keeps_unknown_totals_separate_from_reported_zeros() -> None:
    known = usage_row(
        {"input": 10, "output": 0, "total": 10},
        bucket_start_utc="2026-01-01T00:05:00Z",
        input_positive_cache_requests=0,
        raw_provided_usage_sums={"input": 9},
    )
    partial = usage_row(
        {"input": 3, "output": 0},
        bucket_start_utc="2026-01-01T00:10:00Z",
        input_positive_cache_requests=0,
        total_known_requests=0,
    )
    other = {**known, "bucket_start_utc": "2026-01-01T01:00:00Z"}

    mixed, complete = aggregate_records([normalize_row(row) for row in (other, known, partial)], hourly_bucket)

    assert mixed["total_tokens"] is None
    assert mixed["output_tokens"] == 0
    assert mixed["normalized_field_nulls"] == {
        "total_tokens": 1,
        "total_reconciliation_delta": 1,
        "reasoning_output_tokens": 2,
    }
    assert mixed["total_token_source"] == "unreported,usage_details.total"
    assert mixed["raw_usage_sums"] == {"input": 13, "output": 0, "total": 10}
    assert mixed["raw_provided_usage_sums"] == {"input": 9}
    assert complete["total_tokens"] == 10
    assert complete["total_token_source"] == "usage_details.total"


def test_transport_provider_does_not_override_model_family() -> None:
    assert resolve_provider(
        {"model": "gemini-3.5-flash-lite", "payment_lane": "unknown_route_scope", "provider_observed": "anthropic"}
    ) == ("unknown", "manufacturer_unresolved_provider_observed_not_authoritative")


def test_completed_extraction_removes_only_used_checkpoints(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    start = datetime(2026, 1, 1, tzinfo=UTC)
    end = start + timedelta(hours=1)
    used = write_checkpoint(tmp_path, start, end, [])
    later = write_checkpoint(tmp_path, end, end + timedelta(hours=1), [])
    report = tmp_path / "other-report.json.gz"
    report.write_bytes(gzip.compress(b"[]"))
    output = tmp_path / "evidence"
    monkeypatch.setattr(
        sys,
        "argv",
        [
            "extract",
            "--start",
            start.isoformat(),
            "--end",
            end.isoformat(),
            "--checkpoint-dir",
            str(tmp_path),
            "--output-dir",
            str(output),
            "--skip-identifier-audit",
        ],
    )

    main()

    assert not used.exists()
    assert later.exists()
    assert gzip.decompress(report.read_bytes()) == b"[]"
    assert (output / "langfuse-usage-weekly.json").is_file()


if __name__ == "__main__":
    pytest_bazel.main()
