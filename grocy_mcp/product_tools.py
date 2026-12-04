"""Product create, edit and delete batch tools."""

from __future__ import annotations

from typing import Annotated, Any

from fastmcp import FastMCP
from fastmcp.dependencies import Depends
from pydantic import Field

from grocy_mcp.batch_context import BatchContext, format_exc
from grocy_mcp.client import GrocyClient
from grocy_mcp.grocy_types import EntityType
from grocy_mcp.mcp_types import MAX_BATCH_SIZE, CreateError, CreateOk, CreateProductItem, EditOk, EditProductItem


def register_product_tools(mcp: FastMCP, ctx: BatchContext) -> None:
    client_dependency = Depends(ctx.client_provider)

    async def _resolve_product_references(client: GrocyClient, body: dict[str, Any]) -> None:
        for field, column, kind in (
            ("location", "location_id", EntityType.LOCATION),
            ("stock_qu", "qu_id_stock", EntityType.QUANTITY_UNIT),
            ("purchase_qu", "qu_id_purchase", EntityType.QUANTITY_UNIT),
            ("consume_qu", "qu_id_consume", EntityType.QUANTITY_UNIT),
            ("parent_product", "parent_product_id", EntityType.PRODUCT),
            ("product_group", "product_group_id", EntityType.PRODUCT_GROUP),
        ):
            if field in body:
                ref = body.pop(field)
                body[column] = await ctx.resolve_id(client, kind, ref) if ref is not None else None

    @mcp.tool()
    async def products_create(
        items: Annotated[
            list[CreateProductItem], Field(description=f"Products to create. Max {MAX_BATCH_SIZE} per call.")
        ],
        client: GrocyClient = client_dependency,
    ) -> list[CreateOk | CreateError]:
        """Create one or more products.

        Each item needs `name`, `stock_qu`, `location`, and
        `default_best_before_days` — the last one is required with no
        default so you have to decide the product's shelf-life policy
        up front rather than one silently getting applied. All entity
        references (`stock_qu`, `location`, `purchase_qu`, `product_group`)
        take names or IDs and resolve via `quantity_units_list` /
        `locations_list` / `product_groups_list`. `purchase_qu` defaults to
        `stock_qu` when omitted. When `purchase_qu` differs from
        `stock_qu`, Grocy auto-creates a product-specific factor=1
        `quantity_unit_conversions` row (unless a matching conversion
        already exists, e.g. from a global default). Adjust it via
        `entities_list` / `entity_update` on `quantity_unit_conversions`
        if the real factor is not 1. Failed items return errors without
        aborting the others.

        Pair with `locations_create` and `quantity_units_create` to bring
        up a fresh Grocy instance from scratch; use `products_edit` /
        `product_delete` for mutations after creation.
        """

        async def _create(item: CreateProductItem) -> CreateOk:
            body = item.model_dump(exclude_none=True)
            await _resolve_product_references(client, body)
            body.setdefault("qu_id_purchase", body["qu_id_stock"])
            body.setdefault("qu_id_consume", body["qu_id_stock"])
            return await ctx.create_object(client, "/objects/products", body, describe=f"create product {item.name!r}")

        return await ctx.ordered_batch(items, "items", _create, lambda _item, exc: CreateError(error=format_exc(exc)))

    @mcp.tool()
    async def products_edit(
        items: Annotated[list[EditProductItem], Field(description=f"Product edits. Max {MAX_BATCH_SIZE} per call.")],
        client: GrocyClient = client_dependency,
    ) -> list[EditOk | CreateError]:
        """Partial update of one or more products.

        Grocy updates only the fields you supply. Name a nullable field in
        `clear_fields` to clear it. Failed items return errors without
        aborting the others. See also `products_create`,
        `product_delete`, `products_list`.
        """

        async def _edit(item: EditProductItem) -> EditOk:
            product_id = await ctx.resolve_id(client, EntityType.PRODUCT, item.product)
            body = item.model_dump(exclude={"product", "clear_fields"}, exclude_unset=True, exclude_none=True)
            for field in item.clear_fields or ():
                body[field.value] = None
            await _resolve_product_references(client, body)

            await ctx.write_no_content(client, "PUT", f"/objects/products/{product_id}", body=body)
            return EditOk(object_id=product_id)

        return await ctx.ordered_batch(items, "items", _edit, lambda _item, exc: CreateError(error=format_exc(exc)))

    @mcp.tool()
    async def product_delete(
        product: Annotated[int | str, Field(description="Product to delete. Name or ID.")],
        client: GrocyClient = client_dependency,
    ) -> EditOk | CreateError:
        """Delete a product. Also removes every stock entry for the product — irreversible."""
        try:
            product_id = await ctx.resolve_id(client, EntityType.PRODUCT, product)
            await ctx.write_no_content(client, "DELETE", f"/objects/products/{product_id}")
            return EditOk(object_id=product_id)
        except Exception as e:
            return CreateError(error=format_exc(e))
