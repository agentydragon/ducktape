# Grocy MCP follow-ups

## Protocol and tests

- Return MCP `CallToolResult.isError` with actionable detail when **all**
  batch items fail. Keep mixed results successful with per-item errors.
  Test single failure, total failure and partial success over MCP.
- Evaluate isolated [e2e fixtures](grocy_fixtures.py). Session-shared Grocy
  needs UUID suffixes. At 25–30 s per LinuxServer startup, compare a minimal
  PHP/SQLite image, demo reset if available and per-test SQLite replacement.
- [Eval cases and turn logging](eval/TODO.md).

## Finish tool naming

Choose names before extending `<entity>_<verb>` to these groups.

- [Stock queries](expiry_tools.py) and `list_volatile_stock`. Compare
  `stock_query_*` with `volatile_stock_*` for expiring, expired and below-minimum stock.
- [Singletons](tool_metadata.py). Consider dropping `get_` from
  `get_system_info`, `get_db_changed_time` and `get_current_user`. Keep tool access.
- `get_product_stock`, `open_product_stock`. Choose between `product_stock_get` /
  `product_stock_open` and batch `stock_*` tools. Product stock is a derived view.

## Upstream Grocy

Recheck [upstream](https://github.com/grocy/grocy) before filing.
Both gaps persisted on master on 2026-10-28. Retire workarounds only after
[repinning](docs/operations.md#refresh-the-openapi-spec) and passing [e2e tests](test_e2e.py).

- **Freezer dates.** Report v4.6.0 `StockService.php` AddProduct (157–167)
  accepting `default_best_before_days_after_freezing >= -1`. Default zero
  replaces the product date with today. Compare TransferProduct (1331–1341,
  `> 0 || == -1`). [#2721](https://github.com/grocy/grocy/issues/2721)
  concerns form prefill. After the fix, remove the AddItem freezer and product
  lookups for [`compute_default_bbd`](stock_entries.py). Keep case 3 of
  `test_stock_add_applies_default_best_before_days`.
- **OpenAPI.** Submit [missing writable Product fields](fix_openapi_spec.py),
  `Location.active/is_freezer`, `QuantityUnit.active`, `ShoppingListItem.qu_id/done`
  and missing `ShoppingList`, `ProductGroup`, `Recipe` schemas. Precedents
  #1451, #1967, #2198, #2694. [#2772](https://github.com/grocy/grocy/issues/2772)
  covers another schema. Drop only the corresponding local patches.
