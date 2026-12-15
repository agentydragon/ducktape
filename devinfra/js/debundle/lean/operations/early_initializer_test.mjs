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

test("aliasing a hoisted reader can cross a scalar or regex without invoking it", async () => {
  const prefix = "function get() { return item; } const read = get;";
  await checkCapture(prefix + " const item = 5; export { read, item };", 2);
  await checkCapture(prefix + " const item = /word/g; export { read, item };", 2);
});

test("a lexical reader can be copied after its declaration, including through a chain", async () => {
  const prefix = "const get = () => item; ";
  const suffix = " const item = /word/g; export { read, item };";
  await checkCapture(prefix + "const read = get;" + suffix, 2);
  await checkCapture(prefix + "const copy = get; const read = copy;" + suffix, 3);
  await checkCapture(prefix + "const gap = 1; const read = get;" + suffix, 3);
});

test("calling the reader or copying the regex itself hits the temporal dead zone", async () => {
  for (const input of ["get()", "item"]) {
    const source = `const get = () => item; const read = ${input}; const item = /word/g; export { read, item };`;
    const { entry, operation, out } = stageMove(source, [2]);
    refuseStagedSchedule([entry, operation, out], "structural_moved_region_access");
    await assert.rejects(import(pathToFileURL(entry)), ReferenceError);
  }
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
