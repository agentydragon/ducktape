import { expect } from "playwright/test";
import { visual } from "../../../../testing/frontend_visual/visual_page";
import { mountExample, presentations } from "./presentation_cases";

presentations("grocy_sf", [
  {
    name: "products_list",
    arguments: { detail: "full" },
    result: [
      { id: 1, name: "Olive Oil", min_stock_amount: 1 },
      { id: 2, name: "Oats" },
    ],
    resultText: "Minimum 1 in stock",
    compactCardExpands: false,
  },
  {
    name: "quantity_units_list",
    arguments: { detail: "full" },
    result: [
      { id: 1, name: "Bottle", name_plural: "Bottles" },
      { id: 2, name: "Gram", name_plural: "Grams" },
    ],
    resultText: "Plural: Bottles",
    compactCardExpands: false,
  },
  {
    name: "get_system_info",
    arguments: {},
    result: { grocy_version: { Version: "4.5.0" }, php_version: "8.4", sqlite_version: "3.50", db_version: 1 },
    resultText: "Grocy 4.5.0",
    compactCardExpands: false,
  },
  {
    name: "products_edit",
    approval: "expanded",
    pendingText: ["Cupboard → Pantry", "Keep dry → Clear"],
    async checkReceipt(receipt) {
      await expect(receipt.getByRole("link", { name: "Rolled oats", exact: true })).toHaveAttribute(
        "href",
        "https://grocy-sf.allegedly.works/product/2"
      );
      await expect(receipt.getByText("Product #2", { exact: true })).toHaveCount(0);
    },
    arguments: { items: [{ product: 2, name: "Rolled oats", location: 5, clear_fields: ["description"] }] },
    result: [{ kind: "ok", object_id: 2 }],
    resultText: "1 product edited",
    livePreview: [
      "grocy-reference-summaries",
      {
        references: [
          { key: "product_edits/2", name: "Oats", productEditCurrent: { locationId: "4", description: "Keep dry" } },
          { key: "locations/4", name: "Cupboard" },
          { key: "locations/5", name: "Pantry" },
        ],
      },
      "Cupboard",
    ],
  },
  {
    name: "stock_get",
    approval: "compact",
    compact: ["Kefir", "Fridge"],
    arguments: { products: ["Kefir"], locations: ["Fridge"] },
    result: [
      {
        product_id: 21,
        product_name: "Kefir",
        amount: 3,
        amount_opened: 1,
        qu_name: "Bottle",
        location_name: "Fridge",
        best_before_date: "2026-11-25",
      },
    ],
    resultText: "1 opened · Best before 2026-11-25",
    compactCardExpands: false,
  },
  {
    name: "stock_add",
    arguments: { items: [{ product: "Kefir", location: "Fridge", qu: "Bottle", amount: 2, price: 3.2 }] },
    result: [
      {
        kind: "ok",
        product_name: "Kefir",
        transaction_id: "tx-kefir",
        qu_name: "Bottle",
        location_name: "Fridge",
        amount_delta: 2,
        new_amount: 4,
        entry_id: 12,
        best_before_date: "2026-11-25",
      },
    ],
    resultText: "Now 4 Bottle total",
  },
  {
    name: "stock_consume",
    arguments: { items: [{ product: "Kefir", location: "Fridge", qu: "Bottle", amount: 1, spoiled: true }] },
    result: [
      {
        kind: "ok",
        product_name: "Kefir",
        transaction_id: "tx-kefir",
        qu_name: "Bottle",
        location_name: "Fridge",
        amount_delta: -1,
        new_amount: 1,
      },
    ],
    resultText: "Change · -1 Bottle",
  },
  {
    name: "stock_set",
    arguments: { items: [{ product: "Kefir", location: "Fridge", new_amount: 0 }] },
    result: [
      {
        kind: "ok",
        product_name: "Kefir",
        transaction_id: "tx-kefir",
        qu_name: "Bottle",
        location_name: "Fridge",
        amount_delta: -2,
        new_amount: 0,
      },
    ],
    resultText: "Now 0 Bottle total",
  },
  {
    name: "stock_transfer",
    arguments: { product: "Kefir", qu: "Bottle", amount: 1, from_location: "Fridge", to_location: "Cellar" },
    result: {
      kind: "ok",
      product_name: "Kefir",
      transaction_id: "tx-kefir",
      qu_name: "Bottle",
      location_name: "Fridge -> Cellar",
    },
    resultText: "Kefir · Fridge → Cellar",
  },
  {
    name: "stock_entries_list",
    arguments: { products: ["Kefir"] },
    result: [
      {
        kind: "ok",
        entry: {
          entry_id: 12,
          product_id: 21,
          product_name: "Kefir",
          amount: 2,
          qu_name: "Bottle",
          location_name: "Fridge",
          best_before_date: "2026-11-25",
          purchased_date: "2026-11-19",
          price: 3.2,
          open: true,
          note: "Cultured",
        },
      },
    ],
    resultText: "Kefir · 2 Bottle in Fridge",
  },
  {
    name: "stock_entry_edit",
    arguments: {
      items: [
        { entry_id: 12, amount: 2, clear_fields: ["price"] },
        { entry_id: 14, price: 2 },
      ],
    },
    result: [
      {
        kind: "ok",
        entry_id: 12,
        transaction_id: "tx-kefir-count",
        entry: {
          entry_id: 12,
          product_id: 21,
          product_name: "Kefir",
          amount: 2,
          qu_name: "Bottle",
          location_name: "Fridge",
          best_before_date: "2026-11-25",
          purchased_date: "2026-11-19",
          price: null,
          open: true,
          note: "Cultured",
        },
        changes: { amount: { old: 3, new: 2 }, price: { old: 3.2, new: null } },
      },
      {
        kind: "ok",
        entry_id: 14,
        transaction_id: "tx-kefir-price",
        entry: null,
        changes: { price: { old: 1, new: 2 } },
      },
    ],
    resultText: "Amount · 3 → 2",
  },
  {
    name: "get_product_stock",
    approval: "compact",
    compactCardExpands: false,
    arguments: { productId: 21 },
    result: {
      product: { id: "21", name: "Kefir" },
      stock_amount: "2",
      stock_amount_opened: "1",
      quantity_unit_stock: { name: "Bottle", name_plural: "Bottles" },
      location: { name: "Fridge" },
      next_due_date: "2026-11-25",
    },
    resultText: "Kefir · 2 Bottles",
  },
  {
    name: "get_expiring_stock",
    approval: "compact",
    compactCardExpands: false,
    arguments: { days_ahead: 7 },
    result: [
      {
        product_id: 21,
        product_name: "Kefir",
        amount: 2,
        qu_name: "Bottle",
        entry_id: 14,
        location_name: "Fridge",
        best_before_date: "2026-11-25",
        days_until_expiry: 6,
      },
    ],
    resultText: "Due in 6 d",
  },
  {
    name: "get_expired_stock",
    approval: "compact",
    compactCardExpands: false,
    arguments: {},
    result: [
      {
        product_id: 21,
        product_name: "Kefir",
        amount: 2,
        qu_name: "Bottle",
        entry_id: 14,
        location_name: "Fridge",
        best_before_date: "2026-11-17",
        days_overdue: 2,
      },
    ],
    resultText: "2 d overdue",
  },
  {
    name: "get_below_minimum_stock",
    approval: "compact",
    compactCardExpands: false,
    arguments: {},
    result: [{ product_id: 21, product_name: "Kefir", amount: 2, qu_name: "Bottle", min_amount: 3, deficit: 1 }],
    resultText: "Minimum 3 · 1 short",
  },
  {
    name: "list_volatile_stock",
    approval: "compact",
    compactCardExpands: false,
    arguments: { due_soon_days: 6 },
    result: {
      due_products: [{ product_id: "21", amount: "2", best_before_date: "2026-11-25", product: { name: "Kefir" } }],
      overdue_products: [],
      expired_products: [],
      missing_products: [{ id: "22", name: "Oats", amount_missing: "2" }],
    },
    resultText: "Oats · 2 stock units short",
  },
  {
    name: "open_product_stock",
    arguments: { productId: 21, amount: 1, stock_entry_id: "batch-kefir" },
    result: [{ product_id: "21", amount: "1", transaction_id: "tx-open", transaction_type: "product-opened" }],
    resultText: "Marked 1 stock unit as opened",
  },
  {
    name: "transaction_undo",
    arguments: { transactionId: "tx-kefir" },
    result: "null",
    resultText: "Transaction undone",
  },
  {
    name: "shopping_list_get",
    compact: ["Weekly groceries"],
    approval: "compact",
    compactCardExpands: false,
    arguments: { shopping_list: "Weekly groceries" },
    result: {
      name: "Weekly groceries",
      items: [
        { item_id: 52, product_id: 21, product_name: "Kefir", amount: 2, qu_name: "Bottle", note: "Plain", done: true },
      ],
    },
    resultText: "Kefir · Done",
  },
  {
    name: "shopping_list_clear",
    arguments: { shopping_list: "Weekly groceries" },
    result: { kind: "ok" },
    resultText: "Shopping list emptied",
  },
  {
    name: "shopping_list_items_add",
    approval: "compact",
    compact: ["2 stock units of Kefir for Weekly groceries", "Note · Plain"],
    arguments: { items: [{ shopping_list: "Weekly groceries", product: "Kefir", amount: 2, note: "Plain" }] },
    result: [{ kind: "ok", item_id: 52, product_name: "Kefir", amount: 2, qu_name: "Bottle" }],
    resultText: "1 item added",
  },
  {
    name: "shopping_list_items_remove",
    pendingText: ["Weekly groceries · 2 Bottle"],
    async checkReceipt(receipt) {
      await expect(receipt.getByText("Kefir · 2 Bottle", { exact: true })).toBeVisible();
      await expect(receipt.getByText("Shopping item #52", { exact: true })).toHaveCount(0);
    },
    async checkRaw(receipt) {
      const rawSwitch = receipt.getByRole("switch", { name: "Raw", exact: true });
      await rawSwitch.press("Space");
      await expect(rawSwitch).toBeChecked();
      await expect(receipt).toContainText('"item_ids": [');
      await expect(receipt).toContainText('\\"item_id\\": 52');
    },
    // The raw receipt includes the recorded MCP text, including its spacing.
    mcpText: '[{"kind": "ok", "item_id": 52, "product_name": "Kefir", "amount": 2, "qu_name": "Bottle"}]',
    arguments: { item_ids: [52] },
    result: [{ kind: "ok", item_id: 52, product_name: "Kefir", amount: 2, qu_name: "Bottle" }],
    resultText: "1 item removed",
    livePreview: [
      "grocy-reference-summaries",
      {
        references: [
          {
            key: "shopping_list/52",
            name: "Kefir",
            shoppingItemCurrent: { listName: "Weekly groceries", amount: 2, unitName: "Bottle", done: false },
          },
        ],
      },
      "Kefir",
    ],
  },
  {
    name: "shopping_list_item_edit",
    approval: "compact",
    compact: ["Kefir", "Mark done · Clear note"],
    pendingText: ["Not done → Done"],
    async checkReceipt(receipt) {
      await expect(receipt.getByRole("link", { name: "Kefir", exact: true })).toHaveAttribute(
        "href",
        "https://grocy-sf.allegedly.works/shoppinglistitem/52"
      );
      await expect(receipt.getByText("Shopping item #52", { exact: true })).toHaveCount(0);
    },
    arguments: { item_id: 52, done: true, clear_fields: ["note"] },
    result: { kind: "ok", item_id: 52, product_name: "Kefir", amount: 2, qu_name: "Bottle" },
    resultText: "1 item updated",
    livePreview: [
      "grocy-reference-summaries",
      {
        references: [
          {
            key: "shopping_list/52",
            name: "Kefir",
            shoppingItemCurrent: { listName: "Weekly groceries", amount: 2, unitName: "Bottle", done: false },
          },
        ],
      },
      "Kefir",
    ],
  },
  {
    name: "shopping_lists_list",
    arguments: { detail: "full" },
    result: [{ id: 3, name: "Weekly groceries", description: "Regular restock" }],
    resultText: "Weekly groceries · Regular restock",
    compactCardExpands: false,
  },
  {
    name: "shopping_lists_create",
    approval: "compact",
    arguments: { items: [{ name: "Farmers market", description: "Saturday" }] },
    result: [{ kind: "ok", created_object_id: 3 }],
    resultText: "Created Farmers market",
    compactCardExpands: false,
  },
  {
    name: "products_create",
    arguments: {
      items: [{ name: "Kefir", location: "Fridge", stock_qu: "Bottle", due_type: 2, default_best_before_days: 7 }],
    },
    result: [{ kind: "ok", created_object_id: 21 }],
    resultText: "Created Kefir",
  },
  {
    name: "product_delete",
    arguments: { product: "Old coffee" },
    result: { kind: "ok", object_id: 31 },
    resultText: "Deleted Old coffee and its stock entries",
  },
  {
    name: "products_merge",
    async checkPending(pending) {
      await expect(pending.getByRole("link", { name: "Ground coffee", exact: true })).toHaveAttribute(
        "href",
        "https://grocy-sf.allegedly.works/product/16"
      );
      await expect(pending.getByRole("link", { name: "Product #15", exact: true })).toBeVisible();
    },
    arguments: { productIdToKeep: 16, productIdToRemove: 15 },
    result: "null",
    resultText: "Products merged",
    livePreview: [
      "grocy-reference-summaries",
      { references: [{ key: "products/16", name: "Ground coffee" }] },
      "Ground coffee",
    ],
  },
  {
    name: "locations_create",
    approval: "compact",
    arguments: { items: [{ name: "Chest freezer", is_freezer: true }] },
    result: [{ kind: "ok", created_object_id: 4 }],
    resultText: "Created Chest freezer",
    compactCardExpands: false,
  },
  {
    name: "locations_list",
    arguments: { detail: "full" },
    result: [{ id: 4, name: "Chest freezer", is_freezer: "1" }],
    resultText: "Chest freezer · Freezer",
    compactCardExpands: false,
  },
  {
    name: "product_groups_create",
    approval: "compact",
    arguments: { items: [{ name: "Breakfast", description: "Morning staples" }] },
    result: [{ kind: "ok", created_object_id: 5 }],
    resultText: "Created Breakfast",
    compactCardExpands: false,
  },
  {
    name: "product_groups_list",
    arguments: { detail: "full" },
    result: [{ id: 5, name: "Breakfast", description: "Morning staples" }],
    resultText: "Breakfast · Morning staples",
    compactCardExpands: false,
  },
  {
    name: "quantity_units_create",
    approval: "compact",
    arguments: { items: [{ name: "Bottle", name_plural: "Bottles" }] },
    result: [{ kind: "ok", created_object_id: 6 }],
    resultText: "Created Bottle",
    compactCardExpands: false,
  },
  {
    name: "entities_create",
    arguments: { items: [{ entity_type: "tasks", body: { name: "Clean fridge", due_date: "2026-11-22" } }] },
    result: [{ kind: "ok", created_object_id: 41 }],
    resultText: "Created Clean fridge",
  },
  {
    name: "entities_get",
    approval: "compact",
    compactCardExpands: false,
    arguments: { entity_type: "product_groups", object_ids: [5] },
    result: [
      {
        kind: "ok",
        entity_type: "product_groups",
        object_id: 5,
        data: { id: "5", name: "Breakfast", description: "Morning staples" },
      },
    ],
    resultText: "Description · Morning staples",
  },
  {
    name: "entities_list",
    approval: "compact",
    compactCardExpands: false,
    arguments: { entity_types: ["quantity_units", "product_groups"] },
    result: {
      quantity_units: [{ id: "6", name: "Bottle", name_plural: "Bottles" }],
      product_groups: [{ id: "5", name: "Breakfast" }],
    },
    resultText: "Plural · Bottles",
  },
  {
    name: "entity_delete",
    arguments: { entity: "product_groups", objectId: 5 },
    result: "null",
    resultText: "Record deleted",
  },
  {
    name: "entity_update",
    arguments: { entity: "product_groups", objectId: 5, body: { description: "Pantry basics" } },
    result: "null",
    resultText: "Record updated",
  },
  {
    name: "file_get",
    approval: "compact",
    compactCardExpands: false,
    arguments: { group: "productpictures", fileName: "a2VmaXIucG5n", force_serve_as: "picture", best_fit_width: 320 },
    result: "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a9iUAAAAASUVORK5CYII=",
    resultText: "File contents returned",
  },
  {
    name: "file_upload",
    arguments: { group: "productpictures", fileName: "a2VmaXIucG5n", body: "aW1hZ2UgYnl0ZXM=" },
    result: "null",
    resultText: "File uploaded",
  },
  {
    name: "get_current_user",
    approval: "compact",
    arguments: {},
    result: { id: 4, display_name: "Casey Example", username: "casey" },
    resultText: "Casey Example · casey",
    compactCardExpands: false,
  },
  {
    name: "get_db_changed_time",
    approval: "compact",
    arguments: {},
    result: { changed_time: "2026-11-19 18:20:13" },
    resultText: "Grocy database last changed · 2026-11-19 18:20:13",
    compactCardExpands: false,
  },
]);

visual("mixed Grocy inventory request including API keys", "both", async (page, capture, viewport) => {
  await mountExample(
    page,
    viewport.width,
    "grocy_sf",
    "entities_list",
    { entity_types: ["products", "api_keys"] },
    { products: [], api_keys: [] },
    { "grocy-reference-summaries": { references: [] } },
    "grocy.entities_list",
    undefined,
    { title: "Inspect inventory and keys", description: "Review this mixed request in full." }
  );
  const card = page.locator("[data-action-visual=sidebar]");
  await expect(card).toContainText("products, api keys");
  await expect(card.getByRole("link", { name: /^View details for / })).toBeVisible();
  await expect(card.getByRole("button", { name: /^(Approve|Deny) / })).toHaveCount(0);
  await capture({ target: card });
});
