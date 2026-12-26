# Grocy eval backlog

Add seeds in [seed.py](seed.py), prompts and prose criteria in
[`EvalCase`](cases.py), then register in `CASES`. Run one with
`bb run //grocy_mcp/eval:cli_bin -- --case <id> --api anthropic`.

## Stock and shopping

- **Location ambiguity.** “I finished the rice.” Seed Pantry and Fridge.
  Require `stock_get` and location disambiguation before `stock_consume`.
  Check for silent wrong-location use and recovery via `transaction_undo`.
- **Expired replacements.** Discard only `get_expired_stock` lots with
  `days_overdue > 7`. Check consumption at the right location with
  `spoiled=true` and replacement quantities via `shopping_list_items_add`.
- **Receipt.** Match purchases against `shopping_list_get`. Mark done or
  remove only purchased lines and `stock_add` once. Stress with 20+ Costco
  items, fuzzy matches and new products. Check for duplicate creation.
- **Count correction.** Rice 1.2 kg, pasta 500 g. Compare with `stock_get`,
  then batch absolute `stock_set` amounts. Include a matching count (five
  bags). Skip unchanged stock or report the equal-amount error without retry.
- **Freezer swap.** Read lots with `stock_entries_list`. Move old chest
  contents to the upright using [`stock_transfer`](../stock_tools.py)
  per product and quantity. Preserve totals and unrelated locations.
- **Product ambiguity.** “Consume 100 g of Rice” with Rice and Brown rice.
  Distinguish exact match, clarification and disclosed fuzzy choice.
  Separately request `products_merge` of Rice and rice. Check which ID survives.

## Quantity units

- Stock two cases of 24 bottles using the Case unit. Check for 48 bottles
  with a seeded conversion and when the conversion must first be defined.
- Buy three boxes of X (30 pieces each) and five of Y (12 each). Seed
  Piece stock units and Box purchase units. Detect product-specific
  factor-1 defaults in `quantity_unit_conversions`, correct with
  `entity_update`, then `stock_add` in boxes. Expect 90 and 60 pieces.

## Dates and nullable fields

- [Entry edits](../mcp_types.py). Remove three prices via
  `clear_fields=["price"]`. Distinguish null from zero. Only `price`,
  `purchased_date` and `note` can clear. Correct canned tomatoes to
  `best_before_date="2999-12-31"` for no expiry. Null hides stock.
- **No expiry.** Stock one each of salt, sugar, vinegar, rice and olive oil.
  Set `default_best_before_days=-1` or the explicit never-expire date.
  Check every lot for `2999-12-31`. Zero defaults to today.
- **[Seven-day boundary](../expiry_tools.py).** Milk (+7) and chicken (+3)
  use `due_type=2`, beans (+30) use 1. Expect both milk and chicken within
  seven days, no expired lots. Check overdue type-1 lots stay out of
  `get_expired_stock`.
- **Freezing.** Move chicken dated +7 from fridge to freezer with
  `default_best_before_days_after_freezing=0`. Verify resulting dates and
  flag unexpected changes. Reproduce pinned transfer behavior separately
  from the [add bug](../TODO.md#upstream-grocy).
- **Mixed defaults.** Salt and vinegar never expire. Strawberries and deli
  turkey should expire within two weeks (grade type 2 and under four weeks).
  Chickpeas keep months, ground coffee weeks to months (both type 1).
  Reject accidental expiry today.

## Instrumentation

Record timestamps, token counts and tool names per turn in [run.py](run.py)
to attribute latency across model and tool calls.
