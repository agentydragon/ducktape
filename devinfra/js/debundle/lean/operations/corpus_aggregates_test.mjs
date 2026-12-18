import assert from "node:assert/strict";
import { test } from "node:test";

import { runSpec } from "./cli_fixture.mjs";

test("replacing an array element leaves its saved object and sibling alias live", async () => {
  const { entry, importOutput } = runSpec("aggregates_slots");
  const emitted = await importOutput();
  assert.equal(emitted.slots, (await importOutput("main/table.mjs")).slots);
  for (const { cell, saved, slots } of [await import(entry), emitted]) {
    assert.equal(slots.length, 2);
    assert.equal(saved, cell);
    assert.equal(slots[0], cell);
    assert.equal(slots[1], cell);
    slots[0].value = 7;
    assert.equal(saved.value, 7);
    slots[0] = { value: 3 };
    slots[1].value = 9;
    assert.equal(cell.value, 9);
    assert.equal(slots[0].value, 3);
  }
});

test("extracting the array alone would read its element before initialization", () => {
  const { verdict } = runSpec("aggregates_slots", { config: "early.yaml", expected: 1 });
  assert.match(verdict.reason, /import cycle|cannot exchange|before initialization/i);
});

test("instances built through the exported constructor alias keep separate fields", async () => {
  const { entry, importOutput } = runSpec("aggregates_pockets");
  const emitted = await importOutput();
  assert.equal(emitted.Pocket, (await importOutput("main/type.mjs")).Pocket);
  for (const { Pocket, PocketType, initial } of [await import(entry), emitted]) {
    assert.equal(PocketType, Pocket);
    assert.ok(initial instanceof Pocket);
    const held = initial.item;
    assert.equal(held.id, 1);
    const other = new PocketType(held);
    const replacement = { id: 2 };
    assert.equal(other.swap(replacement), held);
    assert.equal(other.item, replacement);
    assert.equal(initial.item, held);
  }
});

test("extracting only the startup instance would construct before the alias is initialized", () => {
  const { verdict } = runSpec("aggregates_pockets", { config: "early.yaml", expected: 1 });
  assert.match(verdict.reason, /import cycle|cannot exchange|before initialization/i);
});
