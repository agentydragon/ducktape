import assert from "node:assert/strict";
import { test } from "node:test";

import { runSpec } from "../../cli_fixture.mjs";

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

for (const config of ["config.yaml", "reverse.yaml"]) {
  test(`two owners share one object until the writer replaces its binding: ${config}`, async () => {
    const { entry, importOutput } = runSpec("aggregates_shared", { config, flags: ["--renames=off"] });
    const emitted = await importOutput();
    assert.equal((await importOutput("main/reader.mjs")).read, emitted.read);
    assert.equal((await importOutput("main/writer.mjs")).replace, emitted.replace);
    for (const api of [await import(entry + "?" + config), emitted]) {
      const { read, replace, seed } = api;
      assert.equal(read(), seed);
      assert.equal(api.right, seed);
      api.right.value = 7;
      assert.equal(read().value, 7);
      const next = { value: 9 };
      replace(next);
      assert.equal(api.right, next);
      assert.equal(read(), api.left);
      assert.equal(read(), seed);
      assert.equal(read().value, 7);
    }
  });
}

test("extracting the reader alone would initialize its alias before seed", () => {
  const { verdict } = runSpec("aggregates_shared", { config: "early.yaml", flags: ["--renames=off"], expected: 1 });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(verdict.refusal.blocker, "schedule-proof");
});
