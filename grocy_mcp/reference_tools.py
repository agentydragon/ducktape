"""List and create tools for reference data: products, locations, units, groups and shopping lists."""

from __future__ import annotations

from collections.abc import Callable
from typing import Annotated, Any

import httpx2
from fastmcp import FastMCP
from fastmcp.dependencies import Depends
from pydantic import Field

from grocy_mcp.batch_context import BatchContext, format_exc
from grocy_mcp.client import GrocyClient
from grocy_mcp.grocy_types import EntityType
from grocy_mcp.mcp_types import (
    DETAIL_DESC,
    MAX_BATCH_SIZE,
    BriefListItem,
    BriefQuantityUnit,
    CreateError,
    CreateLocationItem,
    CreateOk,
    CreateProductGroupItem,
    CreateQuantityUnitItem,
    CreateShoppingListItem,
    DetailLevel,
    FullLocation,
    FullProduct,
    FullProductGroup,
    FullQuantityUnit,
    FullShoppingList,
)


def register_reference_tools(mcp: FastMCP, ctx: BatchContext) -> None:
    client_dependency = Depends(ctx.client_provider)

    async def _list_reference(
        client: GrocyClient, entity_type: EntityType, detail: DetailLevel, model: Any
    ) -> list[Any]:
        rows = (await client.entities_by_id(entity_type)).values()
        if detail == DetailLevel.BRIEF:
            return [BriefListItem(id=int(row["id"]), name=str(row["name"])) for row in rows]
        return [model.model_validate(row) for row in rows]

    @mcp.tool()
    async def products_list(
        detail: Annotated[DetailLevel, Field(description=DETAIL_DESC)] = DetailLevel.BRIEF,
        client: GrocyClient = client_dependency,
    ) -> list[BriefListItem] | list[FullProduct]:
        """Returns every product defined in this Grocy instance. Create new ones with `products_create`.

        Most tools accept product names directly, so you usually only
        need this when you want the full catalogue or the `full` shape
        (default location, stock QU, etc.).
        """
        return await _list_reference(client, EntityType.PRODUCT, detail, FullProduct)

    @mcp.tool()
    async def locations_list(
        detail: Annotated[DetailLevel, Field(description=DETAIL_DESC)] = DetailLevel.BRIEF,
        client: GrocyClient = client_dependency,
    ) -> list[BriefListItem] | list[FullLocation]:
        """Returns every storage location defined in this Grocy instance. Create new ones with `locations_create`.

        Stock operations accept location names directly; use this when
        you want to see what already exists before `products_create` or
        `stock_add`.
        """
        return await _list_reference(client, EntityType.LOCATION, detail, FullLocation)

    @mcp.tool()
    async def quantity_units_list(
        detail: Annotated[DetailLevel, Field(description=DETAIL_DESC)] = DetailLevel.BRIEF,
        client: GrocyClient = client_dependency,
    ) -> list[BriefQuantityUnit] | list[FullQuantityUnit]:
        """Returns every quantity unit defined in this Grocy instance. Create new ones with `quantity_units_create`.

        Grocy ships with only `Piece` pre-defined; any unit the agent
        needs (Kilogram, Liter, Bag, …) has to be created first. Every
        stock operation needs a `qu`; check here when in doubt. For
        conversions between units, list `quantity_unit_conversions` via
        `entities_list`.
        """
        rows = (await client.entities_by_id(EntityType.QUANTITY_UNIT)).values()
        if detail == DetailLevel.BRIEF:
            return [
                BriefQuantityUnit(id=int(r["id"]), name=str(r["name"]), name_plural=r.get("name_plural")) for r in rows
            ]
        return [FullQuantityUnit.model_validate(r) for r in rows]

    @mcp.tool()
    async def product_groups_list(
        detail: Annotated[DetailLevel, Field(description=DETAIL_DESC)] = DetailLevel.BRIEF,
        client: GrocyClient = client_dependency,
    ) -> list[BriefListItem] | list[FullProductGroup]:
        """Returns every product-group (category) defined in this Grocy instance.

        Pass product-group names or IDs to `products_create` /
        `products_edit`. Create new ones with `product_groups_create`.
        """
        return await _list_reference(client, EntityType.PRODUCT_GROUP, detail, FullProductGroup)

    @mcp.tool()
    async def shopping_lists_list(
        detail: Annotated[DetailLevel, Field(description=DETAIL_DESC)] = DetailLevel.BRIEF,
        client: GrocyClient = client_dependency,
    ) -> list[BriefListItem] | list[FullShoppingList]:
        """Returns every shopping list defined in this Grocy instance.

        This is the list-metadata table (one row per named list like
        "Weekly" or "Costco run"), *not* the items on those lists —
        for items use `shopping_list_get`. Create new lists with
        `shopping_lists_create`.
        """
        return await _list_reference(client, EntityType.SHOPPING_LIST, detail, FullShoppingList)

    async def _simple_batch_create[T](
        client: httpx2.AsyncClient, items: list[T], entity_path: str, to_body: Callable[[T], dict[str, Any]]
    ) -> list[CreateOk | CreateError]:
        """Shared implementation for simple entity creation tools."""

        async def _create(item: T) -> CreateOk:
            return await ctx.create_object(client, entity_path, to_body(item), describe=f"create at {entity_path}")

        return await ctx.ordered_batch(items, "items", _create, lambda _item, exc: CreateError(error=format_exc(exc)))

    @mcp.tool()
    async def locations_create(
        items: Annotated[
            list[CreateLocationItem], Field(description=f"Locations to create. Max {MAX_BATCH_SIZE} per call.")
        ],
        client: GrocyClient = client_dependency,
    ) -> list[CreateOk | CreateError]:
        """Create one or more storage locations.

        Locations are referenced by name everywhere else (stock ops,
        product creation, etc.) — pick stable, distinctive names. Use
        `locations_list` to discover what already exists. Failed items
        return errors without aborting the others.
        """

        def _body(item: CreateLocationItem) -> dict[str, Any]:
            body = item.model_dump(exclude_none=True)
            body["is_freezer"] = int(body["is_freezer"])  # Grocy wants 0/1
            return body

        return await _simple_batch_create(client, items, "/objects/locations", _body)

    @mcp.tool()
    async def quantity_units_create(
        items: Annotated[
            list[CreateQuantityUnitItem], Field(description=f"Units to create. Max {MAX_BATCH_SIZE} per call.")
        ],
        client: GrocyClient = client_dependency,
    ) -> list[CreateOk | CreateError]:
        """Create one or more quantity units.

        Quantity units are referenced by name in stock ops and product
        creation; the singular `name` is what stock operations match
        against. Use `quantity_units_list` to discover what already
        exists. To make units interconvertible (e.g. 1 Pack = 6 Bottles),
        create entries in `quantity_unit_conversions` via `entities_create`
        afterwards. Failed items return errors without aborting the others.
        """
        return await _simple_batch_create(
            client, items, "/objects/quantity_units", lambda item: item.model_dump(exclude_none=True)
        )

    @mcp.tool()
    async def product_groups_create(
        items: Annotated[
            list[CreateProductGroupItem], Field(description=f"Groups to create. Max {MAX_BATCH_SIZE} per call.")
        ],
        client: GrocyClient = client_dependency,
    ) -> list[CreateOk | CreateError]:
        """Create one or more product groups (categories).

        Categorising products is optional in Grocy; these groups show up as
        the `product_group` reference on products. Use `product_groups_list`
        to discover existing groups. Failed items return errors without
        aborting the others.
        """
        return await _simple_batch_create(
            client, items, "/objects/product_groups", lambda item: item.model_dump(exclude_none=True)
        )

    @mcp.tool()
    async def shopping_lists_create(
        items: Annotated[
            list[CreateShoppingListItem], Field(description=f"Lists to create. Max {MAX_BATCH_SIZE} per call.")
        ],
        client: GrocyClient = client_dependency,
    ) -> list[CreateOk | CreateError]:
        """Create one or more shopping lists (metadata).

        This creates the list itself, not items on it — items go through
        `shopping_list_items_add`. Pass the returned list name or ID as
        the `shopping_list` argument to every shopping-list tool. Use
        `shopping_lists_list` to discover existing lists. Failed items
        return errors without aborting the others.
        """
        return await _simple_batch_create(
            client, items, "/objects/shopping_lists", lambda item: item.model_dump(exclude_none=True)
        )
