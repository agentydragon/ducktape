import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "../../cli_fixture.mjs";

test("member templates distinguish superclass keys and resolve a read or call to its selected receiver", async () => {
  // TODO: use a namespace import for the bases once Operations supports it.
  const { entry, importOutput } = runSpec("member_receivers", { flags: ["--renames=on"], chunks: ["bases=bases.mjs"] });
  const api = await importOutput();
  const views = await importOutput("main/views.mjs");
  const readers = await importOutput("main/readers.mjs");
  assert.equal(views.WarmView, api.B);
  assert.equal(views.CoolView, api.A);
  assert.equal(readers.current, api.readChosen);
  assert.equal(readers.advance, api.advanceChosen);
  for (const mod of [await import(entry), api]) {
    assert.deepEqual([new mod.A().kind(), new mod.B().kind()], ["cool", "warm"]);
    assert.deepEqual([mod.readChosen(), mod.readOther()], [7, 3]);
    assert.equal(mod.advanceChosen(), 8);
    assert.deepEqual([mod.readChosen(), mod.readOther()], [8, 3]);
    assert.equal(mod.advanceOther(), 4);
    assert.equal(mod.readChosen(), 8);
  }
});

test("one initializer match claims its declared value and the callee it actually uses", async () => {
  const { entry, importOutput, verdict } = runSpec("member_use_site", { flags: ["--renames=on"] });
  const move = verdict.moves.find(({ owner }) => owner === "counter");
  assert.ok(move, "expected a move into counter");
  assert.deepEqual(move.units, [1, 2]);
  assert.deepEqual(move.members, { 1: { second: "increment" }, 2: { initial: "start" } });
  const api = await importOutput();
  const counter = await importOutput("main/counter.mjs");
  assert.equal(counter.increment, api.second);
  assert.notEqual(counter.increment, api.first);
  assert.equal(counter.start, api.initial);
  for (const mod of [await import(entry), api]) {
    assert.deepEqual([mod.initial, mod.first(2), mod.second(8)], [5, 3, 9]);
  }
});
