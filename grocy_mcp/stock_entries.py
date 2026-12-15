"""Stock entry and best-before-date helpers shared by the Grocy stock tools."""

from __future__ import annotations

import asyncio
import logging
from dataclasses import dataclass
from datetime import date, timedelta
from typing import Any, Self

from grocy_mcp.client import GrocyClient
from grocy_mcp.grocy_types import EntityType
from grocy_mcp.mcp_types import StockEntryDetail

logger = logging.getLogger(__name__)


def parse_date(value: str | None) -> date | None:
    """Parse a Grocy ISO date string to a date object. Returns None for null/empty."""
    if not value:
        return None
    try:
        return date.fromisoformat(value)
    except ValueError:
        logger.warning("unparseable date from Grocy: %r", value)
        return None


def entry_is_open(entry: dict[str, Any]) -> bool:
    return entry.get("open") in (True, 1, "1")


def entry_location_id(entry: dict[str, Any], product: dict[str, Any] | None) -> int:
    location_id = entry.get("location_id")
    if location_id is None:  # Older stock entries use the product's default location.
        location_id = product["location_id"] if product else 0
    return int(location_id)


@dataclass
class StockEntryCatalog:
    products: dict[int, dict[str, Any]]
    unit_names: dict[int, str]
    locations: dict[int, dict[str, Any]]

    @classmethod
    async def load(cls, client: GrocyClient) -> Self:
        products, units, locations = await asyncio.gather(
            client.entities_by_id(EntityType.PRODUCT),
            client.entity_name_map(EntityType.QUANTITY_UNIT),
            client.entities_by_id(EntityType.LOCATION),
        )
        return cls(products, units, locations)

    def location_name(self, location_id: int) -> str:
        location = self.locations.get(location_id)
        return str(location["name"]) if location else f"id={location_id}"

    def describe(self, entry: dict[str, Any]) -> StockEntryDetail:
        product_id = int(entry["product_id"])
        product = self.products.get(product_id)
        product_name = str(product["name"]) if product else f"id={product_id}"
        stock_qu_id = int(product["qu_id_stock"]) if product else None
        return StockEntryDetail(
            entry_id=int(entry["id"]),
            product_id=product_id,
            product_name=product_name,
            amount=float(entry["amount"]),
            qu_name=self.unit_names.get(stock_qu_id, f"id={stock_qu_id}") if stock_qu_id is not None else "stock units",
            location_name=self.location_name(entry_location_id(entry, product)),
            best_before_date=parse_date(entry.get("best_before_date")),
            purchased_date=parse_date(entry.get("purchased_date")),
            price=float(entry["price"]) if entry.get("price") is not None else None,
            open=entry_is_open(entry),
            note=entry.get("note"),
        )


def date_to_str(value: date | None) -> str | None:
    """Convert a date to ISO string for Grocy API. None stays None."""
    return value.isoformat() if value is not None else None


# Grocy sentinel: this string stored in `best_before_date` means "never expires".
NEVER_EXPIRES_BBD = "2999-12-31"


def compute_default_bbd(product: dict[str, Any], *, is_freezer: bool) -> str:
    """Compute BBD from product settings, matching Grocy's documented intent.

    Grocy's per-column sentinels:
      ``-1`` = never expires (returned as ``2999-12-31``)
      ``0``  = unconfigured → today
      ``N > 0`` = today + N days

    We compute client-side instead of letting Grocy fill in the default
    because ``StockService::AddProduct`` in v4.6.0 has a bug in its
    freezer branch: it uses guard ``default_best_before_days_after_freezing >= -1``
    (true for unconfigured products whose freezing default is the schema
    default 0), ignoring ``default_best_before_days`` entirely and
    returning today. The non-freezer branch is correct, so we apply the
    freezer-branch logic here with the guard the transfer branch uses
    (``> 0 || == -1``) and fall through to ``default_best_before_days``
    when the product has no freezing-specific shelf life.
    """
    if is_freezer:
        days_after_freezing = int(product.get("default_best_before_days_after_freezing") or 0)
        if days_after_freezing == -1:
            return NEVER_EXPIRES_BBD
        if days_after_freezing > 0:
            return (date.today() + timedelta(days=days_after_freezing)).isoformat()
    days = int(product.get("default_best_before_days") or 0)
    if days == -1:
        return NEVER_EXPIRES_BBD
    return (date.today() + timedelta(days=days)).isoformat()
