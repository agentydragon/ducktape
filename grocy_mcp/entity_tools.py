"""Generic entity create, list and get batch tools."""

import asyncio
from typing import Annotated, Any

from fastmcp import FastMCP
from fastmcp.dependencies import Depends

from grocy_mcp.batch_context import BatchContext, format_exc, ordered_batch
from grocy_mcp.client import GrocyClient
from grocy_mcp.grocy_types import EntityType, GettableEntityType, ReadableEntityType
from grocy_mcp.mcp_types import CreateError, CreateItem, CreateOk, GetError, GetOk, ShoppingItemNames
from grocy_mcp.shopping_tools import row_name, shopping_product_and_unit


def register_entity_tools(mcp: FastMCP, ctx: BatchContext) -> None:
    client_dependency = Depends(ctx.client_provider)

    @mcp.tool()
    async def entities_create(
        items: Annotated[list[CreateItem], ctx.batch_field("Entities to create.")],
        client: GrocyClient = client_dependency,
    ) -> list[CreateOk | CreateError]:
        """Create entities of any writable type.

        For products, locations, and quantity units prefer the typed
        `products_create`, `locations_create`, `quantity_units_create` —
        they take named fields and resolve `name | id` references for you.
        Use this tool for other writable types such as `shopping_lists`,
        `recipes` and `tasks`. For shopping-list items use `shopping_list_items_add`.

        Each item is `{entity_type, body}` where `body` is a dict of that
        entity's columns. Failed items return errors without aborting the
        others; successes return `created_object_id`.
        """

        async def _create(item: CreateItem) -> CreateOk:
            return await ctx.create_object(
                client, f"/objects/{item.entity_type}", item.body, describe=f"create {item.entity_type}"
            )

        return await ordered_batch(items, _create, lambda _item, exc: CreateError(error=format_exc(exc)))

    @mcp.tool()
    async def entities_list(
        entity_types: Annotated[list[ReadableEntityType], ctx.batch_field("Entity types to fetch.")],
        client: GrocyClient = client_dependency,
    ) -> dict[str, list[Any]]:
        """Fetch every object of one or more entity types.

        For the common reference types prefer the dedicated `products_list`,
        `locations_list`, `quantity_units_list`, `product_groups_list` —
        they support a `brief` mode that returns just `{id, name}` pairs.

        Use this for less common types (`product_barcodes`, `shopping_lists`,
        `quantity_unit_conversions`, …) and for the read-only views
        (`stock`, `stock_log`, `products_last_purchased`, etc.).
        For the items on one shopping list use `shopping_list_get`.

        Returns `{entity_type: [objects, …]}`.
        """

        async def _fetch(entity_type: ReadableEntityType) -> tuple[str, list[Any]]:
            r = await ctx.get_with_retry(client, f"/objects/{entity_type}")
            return str(entity_type), r.json()

        pairs = await asyncio.gather(*[_fetch(et) for et in entity_types])
        return dict(pairs)

    @mcp.tool()
    async def entities_get(
        entity_type: GettableEntityType,
        object_ids: Annotated[list[int], ctx.batch_field("Object IDs to fetch.")],
        client: GrocyClient = client_dependency,
    ) -> list[GetOk | GetError]:
        """Fetch specific objects by ID for one entity type.

        Use this when you already know the IDs (e.g. from `entities_list`,
        `products_list`, or a previous `create_*` call). Each result carries
        `entity_type` and `object_id` so you can match it back. Failed
        fetches return errors without aborting the others. Shopping-list item
        results also include available names for the linked product, list and unit.
        """

        async def _fetch(object_id: int) -> GetOk:
            r = await ctx.get_with_retry(client, f"/objects/{entity_type}/{object_id}")
            data = r.json()
            names = None
            if entity_type == "shopping_list":
                (product, unit), shopping_list = await asyncio.gather(
                    shopping_product_and_unit(ctx, client, data.get("product_id")),
                    ctx.linked_row(client, EntityType.SHOPPING_LIST, data.get("shopping_list_id")),
                )
                names = ShoppingItemNames(
                    product_name=row_name(product), list_name=row_name(shopping_list), unit_name=row_name(unit)
                )
            return GetOk(entity_type=entity_type, object_id=object_id, data=data, shopping_item_names=names)

        return await ordered_batch(
            object_ids,
            _fetch,
            lambda object_id, exc: GetError(entity_type=entity_type, object_id=object_id, error=format_exc(exc)),
        )
