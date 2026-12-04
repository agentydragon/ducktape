"""Shopping-list batch tools."""

from __future__ import annotations

from typing import Annotated, Any

from fastmcp import FastMCP
from fastmcp.dependencies import Depends
from pydantic import Field

from grocy_mcp.batch_context import BatchContext, format_exc
from grocy_mcp.client import GrocyClient
from grocy_mcp.grocy_types import EntityType
from grocy_mcp.mcp_types import (
    MAX_BATCH_SIZE,
    EditShoppingListField,
    ShoppingItem,
    ShoppingListItemError,
    ShoppingListItemOk,
)


def row_name(row: dict[str, Any]) -> str | None:
    name = row.get("name")
    return name if isinstance(name, str) and name.strip() else None


async def shopping_product_and_unit(
    ctx: BatchContext, client: GrocyClient, product_id: object
) -> tuple[dict[str, Any], dict[str, Any]]:
    product = await ctx.linked_row(client, EntityType.PRODUCT, product_id)
    # Grocy stores amount in stock units. The row's qu_id only selects its display unit.
    unit = await ctx.linked_row(client, EntityType.QUANTITY_UNIT, product.get("qu_id_stock"))
    return product, unit


def register_shopping_tools(mcp: FastMCP, ctx: BatchContext) -> None:
    client_dependency = Depends(ctx.client_provider)

    def _set_if_present(body: dict[str, Any], key: str, value: Any) -> None:
        if value is not None:
            body[key] = value

    async def _shopping_products(client: GrocyClient, product_ids: set[int]) -> dict[int, tuple[str, str | None]]:
        if not product_ids:
            return {}
        products = await client.entities_by_id(EntityType.PRODUCT)
        matched = product_ids.intersection(products)
        names: dict[int, tuple[str, str | None]] = {pid: (f"id={pid}", None) for pid in product_ids - matched}
        if matched:
            units = await client.entity_name_map(EntityType.QUANTITY_UNIT)
            for pid in matched:
                product = products[pid]
                unit_id = int(product["qu_id_stock"])
                names[pid] = str(product["name"]), units.get(unit_id, f"id={unit_id}")
        return names

    async def _shopping_receipt(client: GrocyClient, item_id: int, item: dict[str, Any]) -> ShoppingListItemOk:
        product_id = item.get("product_id")
        product, unit = await shopping_product_and_unit(ctx, client, product_id)
        unit_id = product.get("qu_id_stock")
        return ShoppingListItemOk(
            item_id=item_id,
            amount=float(item.get("amount", 1)),
            product_name=row_name(product) or (f"id={product_id}" if product_id is not None else None),
            qu_name=row_name(unit) or (f"id={unit_id}" if unit_id is not None else None),
        )

    @mcp.tool()
    async def shopping_list_get(
        shopping_list: Annotated[int | str, Field(description="Shopping list. Name or ID.")],
        client: GrocyClient = client_dependency,
    ) -> dict[str, Any]:
        """Fetch a shopping list's metadata plus every item on it.

        Each returned item carries `item_id` (pass to
        `shopping_list_item_edit` or `shopping_list_items_remove`),
        `product_name` (null for note-only items), `amount`, `qu_name`,
        `note`, and `done`. Add items with `shopping_list_items_add`; empty
        the list with `shopping_list_clear`.
        """
        list_data = await client.resolve_entity(EntityType.SHOPPING_LIST, shopping_list)
        response = await client.get("/objects/shopping_list", params={"query[]": f"shopping_list_id={list_data['id']}"})
        response.raise_for_status()
        items: list[dict[str, Any]] = response.json()

        product_ids = [int(item["product_id"]) if item.get("product_id") is not None else None for item in items]
        products = await _shopping_products(client, {pid for pid in product_ids if pid is not None})
        result_items = []
        for item, product_id in zip(items, product_ids, strict=True):
            product_name, qu_name = products[product_id] if product_id is not None else (None, None)

            result_items.append(
                {
                    "item_id": int(item["id"]),
                    "product_name": product_name,
                    "product_id": product_id,
                    "amount": float(item.get("amount", 1)),
                    "qu_name": qu_name,
                    "note": item.get("note"),
                    "done": item.get("done") in (True, 1, "1"),
                }
            )

        return {
            "name": str(list_data.get("name", "")),
            "description": list_data.get("description"),
            "items": result_items,
        }

    @mcp.tool()
    async def shopping_list_items_add(
        items: Annotated[list[ShoppingItem], Field(description=f"Items to add. Max {MAX_BATCH_SIZE} per call.")],
        client: GrocyClient = client_dependency,
    ) -> list[ShoppingListItemOk | ShoppingListItemError]:
        """Add items to a shopping list.

        Each item needs a `shopping_list` (the target list, by name or ID).
        Items come in two shapes:

        - Product-linked: set `product` (name or ID) and `amount`.
        - Note-only: leave `product` null and set `note` — for free-form
          reminders like "check if we need paper towels".

        See `shopping_list_get` for the post-add view and
        `shopping_list_item_edit` / `shopping_list_items_remove` /
        `shopping_list_clear` for the other shopping-list operations.
        """

        async def _add(item: ShoppingItem) -> ShoppingListItemOk:
            list_id = await ctx.resolve_id(client, EntityType.SHOPPING_LIST, item.shopping_list)
            body: dict[str, Any] = {"shopping_list_id": list_id, "amount": item.amount}
            if item.product is not None:
                body["product_id"] = await ctx.resolve_id(client, EntityType.PRODUCT, item.product)
            if item.note is not None:
                body["note"] = item.note

            async def _do() -> int:
                r = await client.post("/objects/shopping_list", json=body)
                r.raise_for_status()
                return int(r.json().get("created_object_id", 0))

            item_id = await ctx.retry_mutation(_do, describe=f"add item to shopping list {item.shopping_list!r}")
            return await _shopping_receipt(client, item_id, body)

        return await ctx.ordered_batch(
            items, "items", _add, lambda _item, exc: ShoppingListItemError(error=format_exc(exc))
        )

    @mcp.tool()
    async def shopping_list_item_edit(
        item_id: Annotated[int, Field(description="Shopping-list item ID (from `shopping_list_get`).")],
        amount: Annotated[float | None, Field(description="New amount.")] = None,
        note: Annotated[str | None, Field(description="New free-text note.")] = None,
        done: Annotated[bool | None, Field(description="Mark the item done (checked) or not.")] = None,
        clear_fields: Annotated[
            set[EditShoppingListField] | None,
            Field(
                description=(
                    "Fields to explicitly null out. Only the values in `EditShoppingListField` are nullable "
                    "(just `note`); `amount` and `done` are NOT NULL. To change which product an item points "
                    "at, remove the item with `shopping_list_items_remove` and re-add it via "
                    "`shopping_list_items_add`."
                )
            ),
        ] = None,
        client: GrocyClient = client_dependency,
    ) -> ShoppingListItemOk | ShoppingListItemError:
        """Partial update of one shopping-list item — only the fields you pass change.

        Updates `amount`, `note`, or `done` status. The linked product is
        immutable here; use `shopping_list_items_remove` + re-add via
        `shopping_list_items_add` to re-point.
        """
        try:
            r = await client.get(f"/objects/shopping_list/{item_id}")
            r.raise_for_status()
            current: dict[str, Any] = r.json()

            body: dict[str, Any] = {}
            _set_if_present(body, "amount", amount)
            _set_if_present(body, "note", note)
            _set_if_present(body, "done", int(done) if done is not None else None)
            if EditShoppingListField.NOTE in (clear_fields or ()):
                body["note"] = None

            if body:
                await ctx.write_no_content(client, "PUT", f"/objects/shopping_list/{item_id}", body=body)

            return await _shopping_receipt(client, item_id, current | body)
        except Exception as e:
            return ShoppingListItemError(error=format_exc(e))

    @mcp.tool()
    async def shopping_list_items_remove(
        item_ids: Annotated[
            list[int],
            Field(
                description=f"Shopping-list item IDs to remove (from `shopping_list_get`). Max {MAX_BATCH_SIZE} per call."
            ),
        ],
        client: GrocyClient = client_dependency,
    ) -> list[ShoppingListItemOk | ShoppingListItemError]:
        """Remove specific items from a shopping list.

        For removing every item on a list at once, use
        `shopping_list_clear` instead.
        """

        async def _remove(item_id: int) -> ShoppingListItemOk:
            r = await client.get(f"/objects/shopping_list/{item_id}")
            r.raise_for_status()
            item: dict[str, Any] = r.json()

            await ctx.write_no_content(client, "DELETE", f"/objects/shopping_list/{item_id}")

            return await _shopping_receipt(client, item_id, item)

        return await ctx.ordered_batch(
            item_ids, "item_ids", _remove, lambda _item, exc: ShoppingListItemError(error=format_exc(exc))
        )

    @mcp.tool()
    async def shopping_list_clear(
        shopping_list: Annotated[int | str, Field(description="Shopping list to clear. Name or ID.")],
        client: GrocyClient = client_dependency,
    ) -> dict[str, Any]:
        """Empty a shopping list — removes every item, keeps the list itself.

        Returns `{kind: "ok"}` when Grocy confirms the list was emptied.
        To remove specific items, use `shopping_list_items_remove`.
        """
        list_id = await ctx.resolve_id(client, EntityType.SHOPPING_LIST, shopping_list)
        if list_id == 0:
            raise ValueError("Grocy cannot clear list ID 0 because its clear endpoint treats 0 as the default list.")
        await ctx.write_no_content(
            client,
            "POST",
            "/stock/shoppinglist/clear",
            body={"list_id": list_id},
            describe=f"clear shopping list {list_id}",
        )
        return {"kind": "ok"}
