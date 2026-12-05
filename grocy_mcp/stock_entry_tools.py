"""Per-entry stock list and edit batch tools."""

from __future__ import annotations

from typing import Annotated, Any

from fastmcp import FastMCP
from fastmcp.dependencies import Depends
from pydantic import Field

from grocy_mcp.batch_context import BatchContext, MutationMayHaveAppliedError, format_exc
from grocy_mcp.client import GrocyClient, resolve_entity_id
from grocy_mcp.grocy_types import EntityType
from grocy_mcp.mcp_types import MAX_BATCH_SIZE, EditStockEntryItem, StockEntryEditOk, StockEntryError, StockEntryOk
from grocy_mcp.stock_entries import StockEntryCatalog, entry_is_open


def register_stock_entry_tools(mcp: FastMCP, ctx: BatchContext) -> None:
    client_dependency = Depends(ctx.client_provider)

    async def _read_stock_entry(client: GrocyClient, entry_id: int) -> dict[str, Any]:
        response = await ctx.get_with_retry(client, f"/stock/entry/{entry_id}")
        row: dict[str, Any] | None = response.json()
        if row is None:  # Grocy returns HTTP 200 with JSON null for a retired ID.
            raise ValueError(f"Stock entry {entry_id} was not found.")
        return row

    async def _stock_entries_by_id(
        client: GrocyClient, entry_ids: list[int], catalog: StockEntryCatalog
    ) -> list[StockEntryOk | StockEntryError]:
        async def _fetch(entry_id: int) -> StockEntryOk:
            return StockEntryOk(entry=catalog.describe(await _read_stock_entry(client, entry_id)))

        return await ctx.ordered_batch(
            entry_ids,
            "entry_ids",
            _fetch,
            lambda entry_id, exc: StockEntryError(entry_id=entry_id, error=format_exc(exc)),
        )

    @mcp.tool()
    async def stock_entries_list(
        products: Annotated[
            list[int | str] | None, Field(description="Products (name or ID) — returns every entry for each.")
        ] = None,
        entry_ids: Annotated[list[int] | None, Field(description="Specific stock-entry IDs to fetch.")] = None,
        client: GrocyClient = client_dependency,
    ) -> list[StockEntryOk | StockEntryError]:
        """Fetch individual stock entries — the line items that make up a product's stock.

        Provide exactly one of `products` or `entry_ids`:

        - `products`: every stock entry for each product (by name or ID),
          with dates, prices, and locations. Use for the "what's in
          stock, broken down by purchase" view.
        - `entry_ids`: specific entries by ID — typically obtained from
          a previous `stock_entries_list(products=…)` call so you can
          pass the IDs to `stock_entry_edit`.
        """
        if (products is None) == (entry_ids is None):
            raise ValueError("Provide exactly one of 'products' or 'entry_ids', not both or neither.")

        if not products and not entry_ids:
            return []
        if products is not None:
            ctx.check_batch_size(products, "products")
        elif entry_ids is not None:
            ctx.check_batch_size(entry_ids, "entry_ids")
        catalog = await StockEntryCatalog.load(client)

        if products is not None:
            all_results: list[StockEntryOk | StockEntryError] = []
            for product_ref in products:
                try:
                    product_id = resolve_entity_id(EntityType.PRODUCT, product_ref, catalog.products)
                    r = await ctx.get_with_retry(client, f"/stock/products/{product_id}/entries")
                    entries_data: list[dict[str, Any]] = r.json()
                    for entry_data in entries_data:
                        try:
                            all_results.append(StockEntryOk(entry=catalog.describe(entry_data)))
                        except Exception as e:
                            all_results.append(
                                StockEntryError(entry_id=int(entry_data.get("id", 0)), error=format_exc(e))
                            )
                except Exception as e:
                    all_results.append(StockEntryError(error=format_exc(e)))
            return all_results

        assert entry_ids is not None
        return await _stock_entries_by_id(client, entry_ids, catalog)

    async def _merge_stock_entry(
        client: GrocyClient, item: EditStockEntryItem, current: dict[str, Any]
    ) -> dict[str, Any]:
        body: dict[str, Any] = {
            key: current.get(key)
            # Grocy replaces all eight fields and journals the edit, including the purchase store.
            for key in (
                "amount",
                "best_before_date",
                "purchased_date",
                "price",
                "location_id",
                "shopping_location_id",
                "note",
            )
        }
        body["open"] = entry_is_open(current)
        body.update(item.model_dump(mode="json", include=set(body), exclude_unset=True, exclude_none=True))
        if item.location is not None:
            body["location_id"] = await ctx.resolve_id(client, EntityType.LOCATION, item.location)
        for field in item.clear_fields or ():
            body[field.value] = None
        return body

    @mcp.tool()
    async def stock_entry_edit(
        items: Annotated[list[EditStockEntryItem], Field(description=f"Entry edits. Max {MAX_BATCH_SIZE} per call.")],
        client: GrocyClient = client_dependency,
    ) -> list[StockEntryEditOk | StockEntryError]:
        """Partial update of one or more stock entries.

        For each item, the server reads the current entry, merges your
        changes, and writes back — you don't have to copy-paste unchanged
        fields. Returns one result per input item, in order. Each success
        carries the transaction ID and saved field changes from Grocy's journal.
        The current entry is included when it can be read. Grocy may have
        merged the edited lot into another. To remove a nullable value, name it in
        `clear_fields`. See also `stock_entries_list` to discover IDs.
        """

        async def _edit_one(item: EditStockEntryItem) -> StockEntryEditOk:
            current = await _read_stock_entry(client, item.entry_id)
            body = await _merge_stock_entry(client, item, current)

            async def _put() -> StockEntryEditOk:
                response = await client.put(f"/stock/entry/{item.entry_id}", json=body)
                response.raise_for_status()
                journal = response.json()
                try:
                    sides = {row["transaction_type"]: row for row in journal}
                    old, new = sides["stock-edit-old"], sides["stock-edit-new"]
                    for row in (old, new):
                        row["open"] = row["opened_date"] is not None
                    changes = {key: {"old": old[key], "new": new[key]} for key in body if old[key] != new[key]}
                    return StockEntryEditOk(
                        entry_id=item.entry_id, transaction_id=new["transaction_id"], changes=changes or None
                    )
                except (KeyError, TypeError, ValueError) as exc:
                    raise MutationMayHaveAppliedError(
                        f"edit stock entry {item.entry_id}", "received an incomplete edit journal"
                    ) from exc

            return await ctx.retry_mutation(_put, describe=f"edit stock entry {item.entry_id}")

        results: list[StockEntryEditOk | StockEntryError] = await ctx.ordered_batch(
            items, "items", _edit_one, lambda item, exc: StockEntryError(entry_id=item.entry_id, error=format_exc(exc))
        )
        saved = [result for result in results if isinstance(result, StockEntryEditOk)]
        if saved:
            catalog = await ctx.best_effort("stock entry names", lambda: StockEntryCatalog.load(client))
            current_entries = await _stock_entries_by_id(
                client, [edit.entry_id for edit in saved], catalog or StockEntryCatalog({}, {}, {})
            )
            for edit, current_entry in zip(saved, current_entries, strict=True):
                if isinstance(current_entry, StockEntryOk):
                    edit.entry = current_entry.entry
        return results
