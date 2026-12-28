"""Exercise the Basalt dashboard against isolated Prometheus and Grafana."""

import math
from pathlib import Path

import pytest
import pytest_bazel
from playwright.async_api import expect

from devinfra.testing.output_writer import BoundTestOutputs
from grafana.visual_tests.visual_browser import capture_dashboard, prometheus_dashboard
from testing.frontend_visual.context import FROZEN_NOW_MS

_END = FROZEN_NOW_MS // 1000
_START = _END - 3600


def _samples() -> str:
    job = 'namespace="ollama",job="ollama/basalt"'
    pool = f'{job},model_name="qwen4"'
    container = 'namespace="ollama",container="basalt",pod="basalt-fixture"'
    lines: list[str] = []
    hits = accepted = slow = 0
    for i, timestamp in enumerate(range(_START - 300, _END + 1, 15)):

        def emit(name: str, labels: str, value: float, at: int = timestamp) -> None:
            lines.append(f"{name}{{{labels}}} {value} {at}")

        wave = math.sin(i / 11)
        hits += round(32000 + 4000 * wave)
        accepted += round(900 + 120 * wave)
        slow += int(wave > 0.4)
        emit("up", job, 1)
        emit("basalt_model_state", f'{pool},state="generating"', 1)
        emit("basalt_model_state", f'{pool},state="idle"', 0)
        emit("basalt_model_state", f'{job},model_name="nano",state="unloaded"', 1)
        # nano is unloaded: its slot gauges fall back to placeholder values and must stay out of Slot occupancy.
        emit("basalt_requests_running", f'{job},model_name="nano"', 0)
        emit("basalt_requests_waiting", f'{job},model_name="nano"', 0)
        emit("basalt_request_slots", f'{job},model_name="nano"', 1)
        emit("basalt_requests_running", pool, 2 + int(wave > 0.4))
        emit("basalt_request_slots", pool, 4)
        emit("basalt_decode_tokens_per_second", pool, 640 + 180 * wave)
        emit("basalt_prefill_tokens_per_second", pool, 5000 + 500 * wave)
        emit("basalt_kv_cache_used_tokens", pool, 180000 + 20000 * wave)
        emit("basalt_kv_cache_capacity_tokens", pool, 400000)
        emit("basalt_requests_waiting", pool, int(wave > 0.9))
        emit("basalt_generation_tokens_total", pool, 3000 * i + 2000 * wave)
        emit("basalt_prefix_cache_query_tokens_total", pool, 40000 * (i + 1))
        emit("basalt_prefix_cache_hit_tokens_total", pool, hits)
        emit("basalt_draft_tokens_total", pool, 1500 * (i + 1))
        emit("basalt_draft_tokens_accepted_total", pool, accepted)
        emit("basalt_experts", pool, 10240)
        for bound, n in (("0.1", i), ("0.25", 2 * i), ("1", 3 * i), ("60.0", 3 * i), ("+Inf", 3 * i)):
            emit("basalt_request_queue_time_seconds_bucket", f'{pool},le="{bound}"', n)
        for bound, n in (
            ("0.1", 2 * i),
            ("0.25", 6 * i - slow),
            ("1", 6 * i),
            ("60.0", 6 * i),
            ("+Inf", 6 * i + i // 48),
        ):
            emit("basalt_time_to_first_token_seconds_bucket", f'{pool},le="{bound}"', n)
        for gpu in (0, 1):
            labels = f'{job},gpu="{gpu}",name="RTX 5090"'
            busy = 0.6 + 0.3 * math.sin(i / 13 + gpu * 2)
            emit("basalt_gpu_utilization_ratio", labels, busy)
            emit("basalt_gpu_memory_total_bytes", labels, 32 * 2**30)
            emit("basalt_gpu_memory_used_bytes", labels, (22 + 6 * busy) * 2**30)
            # The KV cache takes slots off GPU 0 for part of the window.
            emit("basalt_gpu_expert_slots", f'{pool},gpu="{gpu}"', 5120 - (1200 if gpu == 0 and wave > 0.5 else 0))
            emit("basalt_gpu_power_watts", labels, 60 + 440 * busy)
        emit("container_memory_working_set_bytes", container, (36 + 2 * wave) * 2**30)
        emit("kube_pod_container_resource_limits", f'{container},resource="memory"', 52 * 2**30)
    return "\n".join([*lines, "# EOF", ""])


@pytest.mark.asyncio
async def test_basalt_dashboard(tmp_path: Path, test_outputs: BoundTestOutputs) -> None:
    async with prometheus_dashboard(
        tmp_path, test_outputs, title="Basalt inference", samples=_samples(), start=_START, end=_END
    ) as (view, url):
        page = view.page
        await page.goto(url, wait_until="domcontentloaded")
        await expect(page.get_by_text("Generated", exact=True).first).to_be_visible()
        await capture_dashboard(view)
        await expect(page.get_by_text("No data", exact=True)).to_have_count(0)
        state = page.get_by_role("region", name="Model state", exact=True)
        await expect(state.get_by_text("qwen4 · generating", exact=True)).to_be_visible()
        await expect(state.get_by_text("qwen4 · idle", exact=True)).to_have_count(0)
        await expect(state.get_by_text("nano · unloaded", exact=True)).to_have_count(0)
        slots = page.get_by_role("region", name="Slot occupancy", exact=True)
        await expect(slots.get_by_text("qwen4 · running", exact=True)).to_be_visible()
        await expect(slots.get_by_text("qwen4 · slots", exact=True)).to_be_visible()
        await expect(slots.get_by_text("nano · slots", exact=True)).to_have_count(0)
        kv = page.get_by_role("region", name="KV cache", exact=True)
        await expect(kv.get_by_text("qwen4 · used", exact=True)).to_be_visible()
        await expect(kv.get_by_text("qwen4 · capacity", exact=True)).to_be_visible()
        queue = page.get_by_role("region", name="Queue time", exact=True)
        await expect(queue.get_by_text("Median", exact=True)).to_be_visible()
        await expect(queue.get_by_text("p95", exact=True)).to_be_visible()
        await expect(page.get_by_role("region", name="Peak waiting requests", exact=True)).to_have_count(0)
        waits = page.get_by_role("region", name="First-token waits over 60 seconds", exact=True)
        await expect(waits.get_by_text("qwen4", exact=True)).to_be_visible()
        for title in ("GPU utilization", "Free VRAM", "GPU power"):
            panel = page.get_by_role("region", name=title, exact=True)
            for legend in ("GPU 0", "GPU 1"):
                await expect(panel.get_by_text(legend, exact=True)).to_be_visible()
        for legend in (
            "New input",
            "Median",
            "p95",
            "Prefix reuse",
            "Draft acceptance",
            "Experts in VRAM",
            "Working set",
            "Limit",
        ):
            await expect(page.get_by_text(legend, exact=True).first).to_be_visible()


if __name__ == "__main__":
    pytest_bazel.main()
