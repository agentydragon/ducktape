import json
from urllib.parse import urlsplit

from playwright.async_api import Request


def older_page_bound(request: Request) -> int | None:
    """The `entity_index` a read of the page before the oldest row held is bounded by; None for any other request."""
    if request.method != "POST" or not urlsplit(request.url).path.endswith("/sync/entities"):
        return None
    body = json.loads(request.post_data or "{}")
    if body.get("where") != "entity_index < $1":
        return None
    return int(body["params"]["1"])
