"""Last successful desktop snapshot shared by the daemon and CLI."""

import json
import logging
from pathlib import Path
from tempfile import NamedTemporaryFile
from typing import Any

from platformdirs import user_cache_dir

from finance.plaid.spend.models import SpendView
from finance.plaid.spend.pace_history_models import PaceHistory

logger = logging.getLogger(__name__)


def timestamp(value: object) -> float:
    # Metadata is optional. A damaged field must not hide a valid view or prevent daemon startup.
    return (
        float(value)
        if isinstance(value, (int, float)) and not isinstance(value, bool) and 0 < value < 253402300800
        else 0.0
    )


def observed_at(view: dict[str, Any]) -> float:
    return SpendView.model_validate(view).generated_at.timestamp()


def view_cache_path() -> Path:
    return Path(user_cache_dir("plaid-spend")) / "view-v2.json"


def read_cached_snapshot(path: Path) -> tuple[dict[str, Any] | None, dict[str, Any]]:
    try:
        snapshot = json.loads(path.read_text())
    except OSError, ValueError:
        return None, {}
    if not isinstance(snapshot, dict):
        return None, {}
    view = snapshot.get("view")
    if not valid_view(view):
        return None, {}
    return view, snapshot


def valid_view(view: Any) -> bool:
    try:
        SpendView.model_validate(view)
    except ValueError:
        return False
    return True


def cached_history(snapshot: dict[str, Any]) -> PaceHistory | None:
    try:
        return PaceHistory.model_validate(snapshot.get("pace_history"))
    except ValueError:
        return None


def write_cached_snapshot(
    path: Path,
    view: dict[str, Any],
    *,
    pace_history: PaceHistory | None,
    last_attempt_at: float = 0.0,
    last_error: str = "",
    last_error_at: float = 0.0,
    last_success_at: float = 0.0,
) -> None:
    try:
        path.parent.mkdir(parents=True, exist_ok=True)
        snapshot = {
            "view": view,
            "pace_history": pace_history.model_dump(mode="json", exclude={"daily", "categories"})
            if pace_history
            else None,
            "last_attempt_at": last_attempt_at,
            "last_error": last_error,
            "last_error_at": last_error_at,
            "last_success_at": last_success_at,
        }
        with NamedTemporaryFile(mode="w", dir=path.parent, delete_on_close=False) as temporary:
            json.dump(snapshot, temporary, separators=(",", ":"))
            temporary.flush()
            Path(temporary.name).replace(path)
    except OSError:
        logger.warning("Could not persist the Plaid Spend view cache", exc_info=True)
