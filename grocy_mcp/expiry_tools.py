"""Expiring, expired and below-minimum stock report tools."""

from __future__ import annotations

import asyncio
from datetime import UTC, date, datetime, timedelta
from typing import Annotated, Any

from fastmcp import FastMCP
from fastmcp.dependencies import Depends
from pydantic import Field

from grocy_mcp.batch_context import BatchContext
from grocy_mcp.client import GrocyClient
from grocy_mcp.grocy_types import EntityType
from grocy_mcp.stock_entries import NEVER_EXPIRES_BBD, StockEntryCatalog


def register_expiry_tools(mcp: FastMCP, ctx: BatchContext) -> None:
    client_dependency = Depends(ctx.client_provider)

    def _lookup_name(product: dict[str, Any], key: str, name_map: dict[int, str]) -> str:
        raw_id = product.get(key)
        if raw_id is None:
            raise ValueError(f"product {product.get('id')} has no {key}")
        return name_map[int(raw_id)]

    async def _stock_by_expiry(client: GrocyClient, *, days_ahead: int | None = None) -> list[dict[str, Any]]:
        today = datetime.now(UTC).date()
        if days_ahead is None:
            filters = [f"best_before_date<{today}"]
        else:
            if days_ahead < 0:
                return []
            last_day = today + timedelta(days=min(days_ahead, (date.max - today).days))
            filters = [f"best_before_date>={today}", f"best_before_date<={last_day}"]

        stock, catalog = await asyncio.gather(
            ctx.get_with_retry(client, "/objects/stock", params={"query[]": filters, "order": "best_before_date"}),
            StockEntryCatalog.load(client),
        )
        result = []
        for row in stock.json():
            product = catalog.products.get(int(row["product_id"]))
            if product is None or not int(product["active"]) or float(row["amount"]) <= 0:
                continue
            if days_ahead is None and int(product["due_type"]) != 2:
                continue
            entry = catalog.describe(row)
            if entry.best_before_date is None or row["best_before_date"] == NEVER_EXPIRES_BBD:
                continue
            remaining = (entry.best_before_date - today).days
            result.append(
                {
                    "entry_id": entry.entry_id,
                    "product_id": entry.product_id,
                    "product_name": entry.product_name,
                    "amount": entry.amount,
                    "qu_name": entry.qu_name,
                    "location_name": entry.location_name,
                    "best_before_date": entry.best_before_date.isoformat(),
                    **({"days_overdue": -remaining} if days_ahead is None else {"days_until_expiry": remaining}),
                }
            )
        return result

    @mcp.tool()
    async def get_expiring_stock(
        days_ahead: Annotated[int, Field(description="Window to look ahead, in days.")],
        client: GrocyClient = client_dependency,
    ) -> list[dict[str, Any]]:
        """Stock due to expire within the next `days_ahead` days.

        Each row is one lot with its `entry_id`, product, amount, stock unit, storage
        location, due date and `days_until_expiry`. Read it with `stock_entries_list(entry_ids=[…])`. For
        already-expired stock use `get_expired_stock`; for low-stock use
        `get_below_minimum_stock`.
        """
        return await _stock_by_expiry(client, days_ahead=days_ahead)

    @mcp.tool()
    async def get_below_minimum_stock(client: GrocyClient = client_dependency) -> list[dict[str, Any]]:
        """Products under their `min_stock_amount` threshold.

        Each row gives product name, current amount, minimum amount,
        unit, and `deficit` (how much is missing). Products with
        `min_stock_amount = 0` never appear here — set the threshold
        via `products_create` / `products_edit`. See also
        `get_expiring_stock` and `get_expired_stock`.
        """
        response = await ctx.get_with_retry(client, "/stock/volatile")
        data = response.json()
        qu_names = await client.entity_name_map(EntityType.QUANTITY_UNIT)

        result = []
        for entry in data.get("missing_products", []):
            product = entry.get("product") or {}
            amount_missing = float(entry.get("amount_missing", 0))
            min_amount = float(product.get("min_stock_amount", 0))
            current = min_amount - amount_missing if amount_missing > 0 else 0

            result.append(
                {
                    "product_id": int(entry.get("id", 0)),
                    "product_name": str(product.get("name", "")),
                    "amount": current,
                    "min_amount": min_amount,
                    "qu_name": _lookup_name(product, "qu_id_stock", qu_names),
                    "deficit": amount_missing,
                }
            )
        return result

    @mcp.tool()
    async def get_expired_stock(client: GrocyClient = client_dependency) -> list[dict[str, Any]]:
        """Stock past the use-by date of a product configured to expire (due_type=2).

        Each row is one lot with its `entry_id`, product, amount, stock unit, storage
        location, due date and `days_overdue`. Read it with `stock_entries_list(entry_ids=[…])`. For things due to expire
        but not yet expired, use `get_expiring_stock`. For low-stock,
        use `get_below_minimum_stock`.
        """
        return await _stock_by_expiry(client)
