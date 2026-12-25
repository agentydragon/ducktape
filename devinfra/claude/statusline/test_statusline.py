"""Tests for statusline models and output rendering."""

import json
import sys
from io import StringIO
from pathlib import Path

import pytest
import pytest_bazel
from syrupy.assertion import SnapshotAssertion

from devinfra.claude.claude_api.statusline import ContextWindow, Input
from devinfra.claude.statusline import statusline
from devinfra.claude.statusline.statusline import _format_context, render

FULL_INPUT_JSON = json.dumps(
    {
        "cwd": "/home/user/code",
        "session_id": "abc12345xyz",
        "transcript_path": "/tmp/transcript.jsonl",
        "model": {"id": "claude-opus-5", "display_name": "Opus 5 (1M context)"},
        "workspace": {"current_dir": "/home/user/code/ducktape", "project_dir": "/home/user/code/ducktape"},
        "version": "1.0.80",
        "output_style": {"name": "default"},
        "cost": {
            "total_cost_usd": 2.41,
            "total_duration_ms": 1320000,
            "total_api_duration_ms": 2300,
            "total_lines_added": 156,
            "total_lines_removed": 23,
        },
        "context_window": {
            "total_input_tokens": 15234,
            "total_output_tokens": 4521,
            "context_window_size": 200000,
            "used_percentage": 7,
            "remaining_percentage": 93,
            "current_usage": {
                "input_tokens": 8500,
                "output_tokens": 1200,
                "cache_creation_input_tokens": 5000,
                "cache_read_input_tokens": 2000,
            },
        },
        "exceeds_200k_tokens": False,
        "vim": {"mode": "NORMAL"},
        "agent": {"name": "test-agent"},
        "worktree": {
            "name": "my-feature",
            "path": "/home/user/.claude/worktrees/my-feature",
            "branch": "worktree-my-feature",
            "original_cwd": "/home/user/code",
            "original_branch": "main",
        },
    }
)


def test_extra_fields_ignored():
    raw = json.dumps({"session_id": "abc", "some_future_field": True, "nested": {"x": 1}})
    data = Input.model_validate_json(raw)
    assert data.session_id == "abc"


def test_null_context_usage():
    raw = json.dumps({"context_window": {"used_percentage": None, "remaining_percentage": None, "current_usage": None}})
    data = Input.model_validate_json(raw)
    assert data.context_window is not None
    assert data.context_window.used_percentage is None
    assert data.context_window.current_usage is None


def test_format_context_no_percentage():
    ctx = ContextWindow(used_percentage=None)
    assert _format_context(ctx) is None


@pytest.mark.parametrize(
    ("pct", "expected_text", "expected_style"),
    [
        pytest.param(8, "ctx:8%", "green", id="low"),
        pytest.param(42, "ctx:42%", "green", id="mid_green"),
        pytest.param(59.9, "ctx:60%", "green", id="boundary_green"),
        pytest.param(60, "ctx:60%", "yellow", id="boundary_yellow"),
        pytest.param(75, "ctx:75%", "yellow", id="mid_yellow"),
        pytest.param(89.9, "ctx:90%", "yellow", id="boundary_yellow_high"),
        pytest.param(90, "ctx:90%", "bold red", id="boundary_red"),
        pytest.param(99, "ctx:99%", "bold red", id="high_red"),
    ],
)
def test_format_context_colors(pct: float, expected_text: str, expected_style: str):
    ctx = ContextWindow(used_percentage=pct)
    result = _format_context(ctx)
    assert result is not None
    assert result.plain == expected_text
    assert result.style == expected_style


@pytest.fixture
def full_input() -> Input:
    return Input.model_validate_json(FULL_INPUT_JSON)


def test_render_subscription(full_input: Input, snapshot: SnapshotAssertion):
    result = render(full_input, is_subscription=True, base_url="", home=Path("/home/user"), daemon_healthy=True)
    assert result == snapshot


def test_render_api_billing(full_input: Input, snapshot: SnapshotAssertion):
    result = render(full_input, is_subscription=False, base_url="", home=Path("/home/user"), daemon_healthy=False)
    assert result == snapshot


def test_render_flat_rate_hides_cost(full_input: Input):
    """Flat-rate subscription (Codex via CLIProxyAPI) — per-session USD cost does not apply."""
    result = render(
        full_input,
        is_subscription=False,
        base_url="https://cli-proxy-api.allegedly.works/v1",
        home=Path("/home/user"),
        daemon_healthy=True,
    )
    assert "$" not in result


def test_render_minimal(snapshot: SnapshotAssertion):
    """Minimal input — no model, no cost, no context."""
    data = Input.model_validate_json("{}")
    result = render(data, is_subscription=False, base_url="", home=None, daemon_healthy=False)
    assert result == snapshot


def test_main_does_not_persist_stdin_payload(monkeypatch: pytest.MonkeyPatch, tmp_path: Path):
    output = StringIO()
    monkeypatch.setattr(sys, "stdin", StringIO(FULL_INPUT_JSON))
    monkeypatch.setattr(sys, "stdout", output)
    monkeypatch.setattr(statusline, "read_credentials", lambda: None)
    monkeypatch.setattr(statusline, "_daemon_healthy", lambda _sock_path: True)
    monkeypatch.setenv("HOME", str(tmp_path / "home"))
    cache_dir = tmp_path / "cache"
    monkeypatch.setenv("XDG_CACHE_HOME", str(cache_dir))

    statusline.main()

    assert "Opus 5" in output.getvalue()
    assert not (cache_dir / "claude-hooks" / "statusline.log").exists()


if __name__ == "__main__":
    pytest_bazel.main()
