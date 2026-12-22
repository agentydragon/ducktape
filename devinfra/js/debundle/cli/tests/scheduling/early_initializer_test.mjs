import assert from "node:assert/strict";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import {
  movedLeaf,
  certifyMove,
  previewAfterRefusal,
  refuseMove,
  refuseStagedSchedule,
  stageMove,
} from "../../check_move.mjs";

async function checkCapture(source, index) {
  const { entry, operation, out } = stageMove(source, [index], movedLeaf);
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
    const { entry, operation, out } = stageMove(source, [2], movedLeaf);
    refuseStagedSchedule([entry, operation, out]);
    await assert.rejects(import(pathToFileURL(entry)), ReferenceError);
  }
});

test("an early call or write would change access to an uninitialized binding", () => {
  const eager = "function get() { return item; } const read = get(); const item = /word/g; export { read, item };";
  assert.match(refuseMove(eager, [2], movedLeaf).reason, /linked state already exposes the region/);
  const write = "item = 9; let item = /word/g; export { item };";
  assert.match(refuseMove(write, [1], movedLeaf).reason, /assignment to imported binding item/);
});

test("a thrown reader exposes the cell even after startup fails", async () => {
  const source = "throw () => item; const item = /word/g; export { item };";
  const { entry, operation, out } = stageMove(source, [1], movedLeaf);
  refuseStagedSchedule([entry, operation, out]);
  await assert.rejects(import(pathToFileURL(entry)), (read) => {
    assert.throws(read, ReferenceError);
    return true;
  });
});

const nativeGlobals = ["--host-promise", "ecmascript"];
const reader = "var box = {read: () => item}; ";
const marker = " var item = /tag/; export {box, aux, item};";

test("a literal RegExp construction cannot invoke a stored reader", async () => {
  const source = reader + "var aux = new RegExp('x');" + marker;
  const { entry, operation, out } = stageMove(source, [2], movedLeaf);
  certifyMove(entry, operation, out, nativeGlobals);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const { box, aux, item } = await import(pathToFileURL(file));
    assert.equal(box.read(), item);
    assert.equal(item.source, "tag");
    assert.equal(aux.source, "x");
  }
  // With no host promise a private write can cross a stopped lookup,
  // but the constructor cannot supply a normal startup certificate.
  previewAfterRefusal([entry, operation, out + "-probe"], { level: "up-to-stop", stop: "RegExp" });
});

test("evaluating a constructor argument can read the previous value", async () => {
  const source = reader + "var aux = new RegExp(box.read());" + marker;
  const { entry, operation, out } = stageMove(source, [2], movedLeaf);
  refuseStagedSchedule([...nativeGlobals, entry, operation, out]);
  const { aux, item } = await import(pathToFileURL(entry));
  assert.equal(aux.source, "(?:)");
  assert.notEqual(aux.source, new RegExp(item).source);
});

test("a throwing constructor can expose the reader before the write", async () => {
  const source = "function RegExp() { throw box; } " + reader + "var aux = new RegExp('x');" + marker;
  const { entry, operation, out } = stageMove(source, [3], movedLeaf);
  refuseStagedSchedule([...nativeGlobals, entry, operation, out]);
  await assert.rejects(import(pathToFileURL(entry)), (box) => {
    assert.equal(box.read(), undefined);
    return true;
  });
});

const factory = "function build(s) { return new RegExp(s); } ";
const invoke = "var aux = build('x');";

test("a closed factory can cross independent initializers without invoking a stored reader", async () => {
  for (const [value, expected] of [
    ["/tag/", /tag/],
    ["7", 7],
    ["{tag: 1}", { tag: 1 }],
  ]) {
    const source = factory + reader + invoke + ` var item = ${value}; export {box, aux, item};`;
    const { entry, operation, out } = stageMove(source, [3], movedLeaf);
    certifyMove(entry, operation, out, nativeGlobals);
    for (const file of [entry, path.join(out, "entry.mjs")]) {
      const { box, aux, item } = await import(pathToFileURL(file));
      assert.equal(box.read(), item);
      assert.deepEqual(item, expected);
      assert.equal(aux.source, "x");
    }
  }
  const { entry, operation, out } = stageMove(factory + reader + invoke + marker, [3], movedLeaf);
  previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "RegExp" });
});

test("factory arguments, side effects and changes to the callee can observe an early write", async () => {
  for (const [source, index, observe] of [
    [factory + reader + "var aux = build(box.read());" + marker, 3, ({ aux }) => assert.equal(aux.source, "(?:)")],
    [
      "function build(s) { box.seen = box.read(); return new RegExp(s); } " + reader + invoke + marker,
      3,
      ({ box }) => assert.equal(box.seen, undefined),
    ],
    [factory + reader + "build = () => box.read();" + invoke + marker, 4, ({ aux }) => assert.equal(aux, undefined)],
  ]) {
    const { entry, operation, out } = stageMove(source, [index], movedLeaf);
    refuseStagedSchedule([...nativeGlobals, entry, operation, out]);
    observe(await import(pathToFileURL(entry)));
  }
});

test("a shadowed factory constructor can throw the reader before initialization", async () => {
  const source = "function RegExp() { throw box; } " + factory + reader + invoke + marker;
  const { entry, operation, out } = stageMove(source, [4], movedLeaf);
  refuseStagedSchedule([...nativeGlobals, entry, operation, out]);
  await assert.rejects(import(pathToFileURL(entry)), (box) => {
    assert.equal(box.read(), undefined);
    return true;
  });
});
