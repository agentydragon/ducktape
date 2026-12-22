import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "../../cli_fixture.mjs";

test("extract a flag table ahead of an independent initializer", async () => {
  const { entry, importOutput } = runSpec("bit_masks", { ecmascript: true });
  const original = await import(entry);
  assert.deepEqual({ ...original }, { base: 3, flags: [32, 33], selected: 1 });
  const moved = await importOutput();
  assert.deepEqual({ ...moved }, { ...original });
  assert.equal((await importOutput("main/masks.mjs")).flags, moved.flags);
});

test("extracting the bit test before its operands would read uninitialized bindings", () => {
  const { verdict } = runSpec("bit_masks", { config: "early.yaml", ecmascript: true, expected: 1 });
  assert.match(verdict.reason, /cycle|initializ|exchange|depend/i);
});
