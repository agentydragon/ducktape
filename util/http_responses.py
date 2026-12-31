"""Shared response helpers for FastAPI/Starlette apps."""

from pathlib import Path

from fastapi.responses import FileResponse
from starlette.responses import Response


def no_store(response: Response) -> None:
    """Mark a response as not cacheable; use as an APIRouter dependency."""
    response.headers["Cache-Control"] = "no-store"


def index_file_response(index: Path) -> FileResponse:
    """Serve a frontend `index.html` without caching."""
    return FileResponse(index, headers={"Cache-Control": "no-store"})
