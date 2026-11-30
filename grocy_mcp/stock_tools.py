"""Stock get, add, consume, set and transfer batch tools."""

from __future__ import annotations

import asyncio
from collections import defaultdict
from datetime import date
from typing import Annotated, Any

import httpx2
from fastmcp import FastMCP
from fastmcp.dependencies import Depends
from pydantic import Field

from grocy_mcp.batch_context import BatchContext, format_exc
from grocy_mcp.client import GrocyClient, resolve_entity_id
from grocy_mcp.grocy_types import EntityType
from grocy_mcp.mcp_types import (
    MAX_BATCH_SIZE,
    PRODUCT_DESC,
    QU_DESC,
    AddItem,
    ConsumeItem,
    SetItem,
    StockEntry,
    StockOpError,
    StockOpOk,
)
from grocy_mcp.stock_entries import (
    StockEntryCatalog,
    compute_default_bbd,
    date_to_str,
    entry_is_open,
    entry_location_id,
    parse_date,
)


def register_stock_tools(mcp: FastMCP, ctx: BatchContext) -> None:
    client_dependency = Depends(ctx.client_provider)

    @mcp.tool()
    async def stock_get(
        products: Annotated[
            list[int | str],
            Field(
                default_factory=list,
                description="Products (name or ID) to restrict to. Empty list = no product filter.",
            ),
        ],
        locations: Annotated[
            list[int | str],
            Field(
                default_factory=list,
                description="Locations (name or ID) to restrict to. Empty list = no location filter.",
            ),
        ],
        client: GrocyClient = client_dependency,
    ) -> list[StockEntry]:
        """Return one row per product and physical storage location, with its amount, stock QU and earliest best-before date.

        Answers "what's in stock?" Filters AND together; pass empty lists
        (the default) for the whole inventory. Use this before
        `stock_consume` / `stock_set` to find which `location` to pass
        when the same product lives in more than one. For per-stock-entry
        detail (line items, prices, dates), use `stock_entries_list`
        instead. In each result, `amount` is total on-hand and already
        includes `amount_opened`; the opened amount is a subset, not an
        additional bucket.
        """
        stock, catalog = await asyncio.gather(
            ctx.get_with_retry(client, "/objects/stock"), StockEntryCatalog.load(client)
        )
        product_ids = {resolve_entity_id(EntityType.PRODUCT, ref, catalog.products) for ref in products}
        location_ids = {resolve_entity_id(EntityType.LOCATION, ref, catalog.locations) for ref in locations}

        lots: defaultdict[tuple[int, int], list[dict[str, Any]]] = defaultdict(list)
        for entry in stock.json():
            product_id = int(entry["product_id"])
            product = catalog.products.get(product_id)
            if product is None or not int(product.get("active", 1)) or (product_ids and product_id not in product_ids):
                continue
            location_id = entry_location_id(entry, product)
            if not location_ids or location_id in location_ids:
                lots[product_id, location_id].append(entry)

        result = []
        for (product_id, location_id), entries in sorted(lots.items()):
            product = catalog.products[product_id]
            dates = (parse_date(entry.get("best_before_date")) for entry in entries)
            unit_id = int(product["qu_id_stock"])
            result.append(
                StockEntry(
                    product_id=product_id,
                    product_name=str(product["name"]),
                    amount=sum(float(entry["amount"]) for entry in entries),
                    amount_opened=sum(float(entry["amount"]) for entry in entries if entry_is_open(entry)),
                    qu_name=catalog.unit_names.get(unit_id, f"id={unit_id}"),
                    location_name=catalog.location_name(location_id),
                    best_before_date=min(filter(None, dates), default=None),
                )
            )
        return result

    async def _best_effort_new_amount(client: httpx2.AsyncClient, product_id: int) -> float | None:
        """Read current stock amount after a mutation. Best-effort, never retried."""
        return await ctx.best_effort(
            f"new_amount for product {product_id}", lambda: _read_new_amount(client, product_id)
        )

    async def _read_new_amount(client: httpx2.AsyncClient, product_id: int) -> float:
        stock_r = await client.get(f"/stock/products/{product_id}")
        stock_r.raise_for_status()
        return float(stock_r.json()["stock_amount"])

    async def _best_effort_entry_id(client: httpx2.AsyncClient, product_id: int, stock_id: str) -> int | None:
        """Resolve a new stock entry's ID from its opaque stock ID."""
        return await ctx.best_effort(
            f"entry_id for stock_id={stock_id} (product {product_id})",
            lambda: _read_entry_id(client, product_id, stock_id),
        )

    async def _read_entry_id(client: httpx2.AsyncClient, product_id: int, stock_id: str) -> int | None:
        r = await client.get(f"/stock/products/{product_id}/entries", params={"query[]": f"stock_id={stock_id}"})
        r.raise_for_status()
        entries: list[dict[str, Any]] = r.json()
        return int(entries[0]["id"]) if entries else None

    async def _stock_mutate(client: GrocyClient, item: AddItem | ConsumeItem | SetItem) -> StockOpOk | StockOpError:
        """Shared implementation for stock_add / stock_consume / stock_set."""
        try:
            product = await client.resolve_entity(EntityType.PRODUCT, item.product)
            location = await client.resolve_entity(EntityType.LOCATION, item.location)
            product_id = int(product["id"])
            if isinstance(item, SetItem) and item.qu is None and item.new_amount != 0:
                raise ValueError("`qu` is required unless `new_amount` is 0 (zeroing-out shortcut).")
            rqu = await client.resolve_qu_for_product(item.qu, product)
            input_amount = item.new_amount if isinstance(item, SetItem) else item.amount
            stock_amount = input_amount * rqu.conversion_factor

            product_name = str(product["name"])
            location_name = str(location["name"])
            body: dict[str, Any] = {"location_id": int(location["id"])}
            applied_best_before_date: date | None = None
            match item:
                case AddItem():
                    endpoint = "add"
                    body["amount"] = stock_amount
                    if item.best_before_date is not None:
                        body["best_before_date"] = date_to_str(item.best_before_date)
                    else:
                        body["best_before_date"] = compute_default_bbd(
                            product, is_freezer=bool(int(location.get("is_freezer") or 0))
                        )
                    applied_best_before_date = parse_date(body["best_before_date"])
                    if item.price is not None:
                        body["price"] = item.price
                    if item.note is not None:
                        body["note"] = item.note
                case ConsumeItem():
                    endpoint = "consume"
                    body["amount"] = stock_amount
                    if item.spoiled:
                        body["spoiled"] = True
                    if item.allow_subproduct_substitution:
                        body["allow_subproduct_substitution"] = True
                case SetItem():
                    endpoint = "inventory"
                    body["new_amount"] = stock_amount
                    if item.best_before_date is not None:
                        body["best_before_date"] = date_to_str(item.best_before_date)
                    if item.price is not None:
                        body["price"] = item.price

            async def _do_post() -> tuple[str | None, float | None, str | None]:
                r = await client.post(f"/stock/products/{product_id}/{endpoint}", json=body)
                r.raise_for_status()
                entries: list[dict[str, Any]] = r.json()
                tx_id = entries[0]["transaction_id"] if entries else None
                stock_id = entries[0].get("stock_id") if entries else None
                amount_delta = sum(float(e.get("amount", 0)) for e in entries) if entries else None
                return tx_id, amount_delta, stock_id

            tx_id, amount_delta, stock_id = await ctx.retry_mutation(
                _do_post, describe=f"stock {endpoint} of {input_amount} {rqu.name} for product {product_name!r}"
            )
            if isinstance(item, AddItem) and stock_id is not None:
                new_amount, entry_id = await asyncio.gather(
                    _best_effort_new_amount(client, product_id), _best_effort_entry_id(client, product_id, stock_id)
                )
            else:
                new_amount = await _best_effort_new_amount(client, product_id)
                entry_id = None
            return StockOpOk(
                product_name=product_name,
                transaction_id=tx_id,
                amount_delta=amount_delta,
                new_amount=new_amount,
                qu_name=rqu.name,
                stock_qu_name=rqu.stock_qu_name,
                location_name=location_name,
                entry_id=entry_id,
                best_before_date=applied_best_before_date,
            )
        except Exception as e:
            return StockOpError(error=format_exc(e))

    async def _stock_batch(client: GrocyClient, items: list[Any]) -> list[StockOpOk | StockOpError]:
        return await ctx.ordered_batch(
            items,
            "items",
            lambda item: _stock_mutate(client, item),
            lambda _item, exc: StockOpError(error=format_exc(exc)),
        )

    @mcp.tool()
    async def stock_add(
        items: Annotated[list[AddItem], Field(description=f"Stock additions. Max {MAX_BATCH_SIZE} per call.")],
        client: GrocyClient = client_dependency,
    ) -> list[StockOpOk | StockOpError]:
        """Add stock for one or more products.

        Each item needs `product`, `amount`, `qu`, and `location`. The `qu`
        must match the product's stock QU or have a defined conversion
        (e.g. "Crate" → "Bottle"); see `quantity_unit_conversions` via
        `entities_list`.

        Returns one result per input item, in order. Each success carries
        a `transaction_id` you can pass to `transaction_undo` to revert
        that single addition, `entry_id` — the new stock entry's ID, for
        `stock_entries_list` / `stock_entry_edit` (best-effort: null if the
        follow-up lookup fails, though the addition itself still succeeded)
        — and `best_before_date` — the date actually applied to the new
        entry, whether you passed it explicitly or it was computed from
        `default_best_before_days` — so you can catch surprises (e.g.
        "expires today") without a follow-up `stock_entries_list` call.
        See also `stock_consume`, `stock_set`, `stock_transfer`.
        """
        return await _stock_batch(client, items)

    @mcp.tool()
    async def stock_consume(
        items: Annotated[list[ConsumeItem], Field(description=f"Stock consumptions. Max {MAX_BATCH_SIZE} per call.")],
        client: GrocyClient = client_dependency,
    ) -> list[StockOpOk | StockOpError]:
        """Consume (use up) stock for one or more products.

        Use `stock_get` first if you don't already know which `location`
        the product is in — Grocy can hold the same product in multiple
        locations, and consuming from the wrong one silently picks the
        first match. See also `stock_add`, `stock_set`,
        `stock_transfer`. Each success carries a `transaction_id` for
        `transaction_undo`.
        """
        return await _stock_batch(client, items)

    @mcp.tool()
    async def stock_set(
        items: Annotated[list[SetItem], Field(description=f"Stock corrections. Max {MAX_BATCH_SIZE} per call.")],
        client: GrocyClient = client_dependency,
    ) -> list[StockOpOk | StockOpError]:
        """Set absolute stock amounts for one or more products.

        Use this for corrections — "we actually have 10 kg of rice, not 3"
        — when you'd otherwise have to compute the delta yourself for
        `stock_add` / `stock_consume`. Grocy figures out whether to add
        or remove to reach `new_amount`. `best_before_date` and `price`
        apply only to units being added; ignored when removing.

        `qu` is optional when `new_amount` is 0: the unit is irrelevant
        when you're just zeroing stock out, so you can omit it and skip
        the per-product `stock_qu` lookup (useful for bulk "empty this
        location" operations). For any nonzero amount, `qu` is required.

        Each success carries a `transaction_id` for `transaction_undo`.
        See also `stock_add`, `stock_consume`, `stock_transfer`.
        """
        return await _stock_batch(client, items)

    @mcp.tool()
    async def stock_transfer(
        product: Annotated[int | str, Field(description=PRODUCT_DESC)],
        amount: Annotated[float, Field(description="Amount to transfer, in `qu` units.")],
        qu: Annotated[int | str, Field(description=QU_DESC)],
        from_location: Annotated[int | str, Field(description="Source location. Name or ID.")],
        to_location: Annotated[int | str, Field(description="Destination location. Name or ID.")],
        client: GrocyClient = client_dependency,
    ) -> StockOpOk | StockOpError:
        """Move stock from one location to another (e.g. Cellar → Fridge).

        Stock totals don't change; only the per-location split does.
        **Freezer warning**: transferring to/from a freezer location
        silently changes the best-before date (using the product's
        `default_best_before_days_after_freezing` /
        `default_best_before_days_after_thawing`). Both settings default
        to 0 (= today); use -1 when frozen/thawed stock should never
        expire. The result's
        `amount_delta` and `new_amount` are null for transfers — Grocy
        doesn't return them. The `transaction_id` works with
        `transaction_undo` to revert. See also `stock_add`,
        `stock_consume`, `stock_set`.
        """
        try:
            prod = await client.resolve_entity(EntityType.PRODUCT, product)
            locations = await client.entities_by_id(EntityType.LOCATION)
            from_id = resolve_entity_id(EntityType.LOCATION, from_location, locations)
            to_id = resolve_entity_id(EntityType.LOCATION, to_location, locations)
            rqu = await client.resolve_qu_for_product(qu, prod)

            product_name = str(prod["name"])
            location_name = f"{locations[from_id]['name']} -> {locations[to_id]['name']}"
            stock_amount = amount * rqu.conversion_factor

            body: dict[str, Any] = {"amount": stock_amount, "location_id_from": from_id, "location_id_to": to_id}

            async def _do() -> str | None:
                r = await client.post(f"/stock/products/{int(prod['id'])}/transfer", json=body)
                r.raise_for_status()
                entries: list[dict[str, Any]] = r.json()
                return entries[0]["transaction_id"] if entries else None

            tx_id = await ctx.retry_mutation(
                _do, describe=f"stock transfer of {amount} {rqu.name} for product {product_name!r}"
            )

            return StockOpOk(
                product_name=product_name,
                transaction_id=tx_id,
                amount_delta=None,
                new_amount=None,
                qu_name=rqu.name,
                stock_qu_name=rqu.stock_qu_name,
                location_name=location_name,
            )
        except Exception as e:
            return StockOpError(error=format_exc(e))
