"""Grocy API entity names. MCP request and response models live in mcp_types.py."""

from enum import StrEnum
from typing import Literal


class EntityType(StrEnum):
    """Entity types ``GrocyClient`` can look up by name or ID.

    Values are the Grocy API path segments (``/objects/{value}``).
    """

    PRODUCT = "products"
    LOCATION = "locations"
    QUANTITY_UNIT = "quantity_units"
    PRODUCT_GROUP = "product_groups"
    SHOPPING_LIST = "shopping_lists"


class WriteableEntityType(StrEnum):
    """Entities accepted by ``entities_create`` via Grocy's ``/objects/{entity}`` endpoint."""

    PRODUCTS = "products"
    PRODUCT_BARCODES = "product_barcodes"
    PRODUCT_GROUPS = "product_groups"
    LOCATIONS = "locations"
    SHOPPING_LOCATIONS = "shopping_locations"
    SHOPPING_LISTS = "shopping_lists"  # list metadata; items via the typed shopping_list tools
    QUANTITY_UNITS = "quantity_units"
    QUANTITY_UNIT_CONVERSIONS = "quantity_unit_conversions"
    RECIPES = "recipes"
    RECIPES_POS = "recipes_pos"
    RECIPES_NESTINGS = "recipes_nestings"
    MEAL_PLAN = "meal_plan"
    MEAL_PLAN_SECTIONS = "meal_plan_sections"
    TASKS = "tasks"
    TASK_CATEGORIES = "task_categories"
    CHORES = "chores"
    BATTERIES = "batteries"
    EQUIPMENT = "equipment"
    USERFIELDS = "userfields"
    USERENTITIES = "userentities"
    USEROBJECTS = "userobjects"
    API_KEYS = "api_keys"


class ReadOnlyEntityType(StrEnum):
    """Grocy's ExposedEntityNoEdit views, audit logs and computed aggregates."""

    STOCK = "stock"
    STOCK_LOG = "stock_log"
    STOCK_CURRENT_LOCATIONS = "stock_current_locations"
    CHORES_LOG = "chores_log"
    PRODUCTS_LAST_PURCHASED = "products_last_purchased"
    PRODUCTS_AVERAGE_PRICE = "products_average_price"
    QUANTITY_UNIT_CONVERSIONS_RESOLVED = "quantity_unit_conversions_resolved"
    RECIPES_POS_RESOLVED = "recipes_pos_resolved"
    BATTERY_CHARGE_CYCLES = "battery_charge_cycles"
    PRODUCT_BARCODES_VIEW = "product_barcodes_view"
    PERMISSION_HIERARCHY = "permission_hierarchy"


type ReadableEntityType = WriteableEntityType | ReadOnlyEntityType
# Shopping-list items support exact lookups. Keep them out of generic collection reads and writes.
type GettableEntityType = ReadableEntityType | Literal["shopping_list"]
