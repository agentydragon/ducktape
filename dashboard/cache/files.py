"""Atomic replacement keeps readers on the previous snapshot until the write succeeds."""

import logging
from pathlib import Path
from tempfile import NamedTemporaryFile

logger = logging.getLogger(__name__)


def timestamp(value: object) -> float:
    # Damaged optional metadata must not hide a valid view.
    return (
        float(value)
        if isinstance(value, (int, float)) and not isinstance(value, bool) and 0 < value < 253402300800
        else 0.0
    )


def write_snapshot(path: Path, data: str) -> None:
    try:
        path.parent.mkdir(parents=True, exist_ok=True)
        with NamedTemporaryFile(mode="w", encoding="utf-8", dir=path.parent, delete_on_close=False) as temporary:
            temporary.write(data)
            temporary.flush()
            Path(temporary.name).replace(path)
    except OSError:
        logger.warning("Could not persist dashboard snapshot at %s", path, exc_info=True)
