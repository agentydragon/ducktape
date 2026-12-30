"""Shared response helpers for FastAPI/Starlette apps."""

from starlette.responses import Response


def no_store(response: Response) -> None:
    """Mark a response as not cacheable; use as an APIRouter dependency."""
    response.headers["Cache-Control"] = "no-store"
