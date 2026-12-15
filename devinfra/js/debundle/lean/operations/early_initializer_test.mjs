import assert from "node:assert/strict";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { certifyMove, refuseMove, refuseStagedSchedule, stageMove } from "./check_move.mjs";

async function checkCapture(source, index) {
  const { entry, operation, out } = stageMove(source, [index]);
  certifyMove(entry, operation, out);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(pathToFileURL(file));
    assert.equal(api.read(), api.item);
  }
}

test("creating a reader captures the cell without observing the regex yet", async () => {
  await checkCapture("const read = () => item; const item = /word/g; export { read, item };", 1);
});

test("aliasing a hoisted reader crosses a scalar but currently blocks a regex", async () => {
  const prefix = "function get() { return item; } const read = get;";
  await checkCapture(prefix + " const item = 5; export { read, item };", 2);
  // The alias never invokes get. This is a proof gap, unlike the eager read below.
  const source = prefix + " const item = /word/g; export { read, item };";
  const refused = refuseMove(source, [2]);
  assert.match(refused.reason, /linked state already exposes the region/);
});

test("an early call or write would change access to an uninitialized binding", () => {
  const eager = "function get() { return item; } const read = get(); const item = /word/g; export { read, item };";
  assert.match(refuseMove(eager, [2]).reason, /linked state already exposes the region/);
  const write = "item = 9; let item = /word/g; export { item };";
  assert.match(refuseMove(write, [1]).reason, /assignment to imported binding item/);
});

test("a thrown reader exposes the cell even after startup fails", async () => {
  const source = "throw () => item; const item = /word/g; export { item };";
  const { entry, operation, out } = stageMove(source, [1]);
  refuseStagedSchedule([entry, operation, out], "structural_moved_region_access");
  await assert.rejects(import(pathToFileURL(entry)), (read) => {
    assert.throws(read, ReferenceError);
    return true;
  });
});
