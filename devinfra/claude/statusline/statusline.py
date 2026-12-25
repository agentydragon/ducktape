"""Render Claude Code session details and hook daemon health from JSON on stdin."""

import os
import socket
import sys
from pathlib import Path
from urllib.parse import urlparse

from rich.console import Console
from rich.text import Text

from devinfra.claude.claude_api.credentials import read_credentials
from devinfra.claude.claude_api.statusline import ContextWindow, Input
from devinfra.claude.session_paths import default_cache_dir, hook_daemon_sock


def _format_context(ctx: ContextWindow | None) -> Text | None:
    if ctx is None or ctx.used_percentage is None:
        return None
    pct = ctx.used_percentage
    if pct >= 90:
        style = "bold red"
    elif pct >= 60:
        style = "yellow"
    else:
        style = "green"
    return Text(f"ctx:{pct:.0f}%", style=style)


def _format_daemon(healthy: bool) -> Text:
    if healthy:
        return Text("daemon ✓", style="green")
    return Text("daemon ✗", style="red")


def _daemon_healthy(sock_path: Path) -> bool:
    """Check the Rust hook daemon health endpoint without importing daemon code."""
    try:
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as sock:
            sock.settimeout(0.5)
            sock.connect(str(sock_path))
            sock.sendall(b"GET /health HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")
            status_line = sock.recv(128).split(b"\r\n", 1)[0]
            return status_line.startswith((b"HTTP/1.1 200", b"HTTP/1.0 200"))
    except OSError:
        return False


def render(data: Input, *, is_subscription: bool, base_url: str, home: Path | None, daemon_healthy: bool) -> str:
    """Render the statusline as a plain string."""
    model_name = (data.model.display_name or data.model.id) if data.model else "unknown"

    cwd = ""
    if data.workspace:
        cwd = data.workspace.current_dir
    elif data.cwd:
        cwd = data.cwd

    if home is not None:
        home_str = str(home)
        if cwd.startswith(home_str):
            cwd = "~" + cwd[len(home_str) :]

    # Codex via CLIProxyAPI also uses a flat-rate subscription.
    flat_rate = is_subscription or urlparse(base_url).hostname == "cli-proxy-api.allegedly.works"
    if flat_rate:
        segments: list[Text] = [Text(f"{model_name} {cwd}")]
    else:
        cost = data.cost.total_cost_usd if data.cost else 0.0
        segments = [Text(f"{model_name} {cwd} ${cost:.2f}")]

    context_text = _format_context(data.context_window)
    if context_text is not None:
        segments.append(context_text)

    segments.append(_format_daemon(daemon_healthy))

    console = Console(highlight=False, file=None, force_terminal=True, width=500)
    with console.capture() as capture:
        console.print(Text(" ").join(segments), end="")
    return capture.get()


def main() -> None:
    raw = sys.stdin.read()

    try:
        log_path = default_cache_dir() / "statusline.log"
        log_path.parent.mkdir(parents=True, exist_ok=True)
        with log_path.open("a") as f:
            f.write(raw + "\n")
    except OSError:
        pass

    data = Input.model_validate_json(raw)

    oauth = read_credentials()
    is_subscription = oauth is not None and oauth.subscription_type is not None

    home_env = os.environ.get("HOME")
    output = render(
        data,
        is_subscription=is_subscription,
        base_url=os.environ.get("ANTHROPIC_BASE_URL", ""),
        home=Path(home_env) if home_env else None,
        daemon_healthy=_daemon_healthy(hook_daemon_sock(data.session_id)),
    )
    sys.stdout.write(output)


if __name__ == "__main__":
    main()
