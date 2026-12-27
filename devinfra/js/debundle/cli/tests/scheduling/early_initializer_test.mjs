import assert from "node:assert/strict";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";
import { observeModule } from "../../../testing/observe_module.mjs";

function move(source, { host, expectedExit = 0, flags = [] } = {}) {
  return runSelectorSpec({
    source,
    owners: [{ name: "moved", bindings: ["item"] }],
    host,
    flags,
    expectedExit,
  });
}

async function checkCapture(source) {
  const { entry, out, verdict } = move(source);
  assert.equal(verdict.guarantee, "all_outcomes");
  for (const file of [entry, `${out}/entry.mjs`]) {
    const api = await import(pathToFileURL(file));
    assert.equal(api.read(), api.item);
  }
}

test("creating a reader captures the cell without observing the regex yet", async () => {
  await checkCapture("const read = () => item; const item = /word/g; export { read, item };");
});

test("aliasing a hoisted reader can cross a scalar or regex without invoking it", async () => {
  const prefix = "function get() { return item; } const read = get;";
  await checkCapture(prefix + " const item = 5; export { read, item };");
  await checkCapture(prefix + " const item = /word/g; export { read, item };");
});

test("a lexical reader can be copied after its declaration, including through a chain", async () => {
  const prefix = "const get = () => item; ";
  const suffix = " const item = /word/g; export { read, item };";
  await checkCapture(prefix + "const read = get;" + suffix);
  await checkCapture(prefix + "const copy = get; const read = copy;" + suffix);
  await checkCapture(prefix + "const gap = 1; const read = get;" + suffix);
});

test("calling the reader or copying the regex itself hits the temporal dead zone", async () => {
  for (const input of ["get()", "item"]) {
    const source = `const get = () => item; const read = ${input}; const item = /word/g; export { read, item };`;
    const { entry, verdict } = move(source, { expectedExit: 1 });
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
    await assert.rejects(import(pathToFileURL(entry)), ReferenceError);
  }
});

test("an early call or write would change access to an uninitialized binding", () => {
  const eager = "function get() { return item; } const read = get(); const item = /word/g; export { read, item };";
  assert.ok(move(eager, { expectedExit: 1 }).verdict.refusal.scheduleFailure);
  const write = "item = 9; let item = /word/g; export { item };";
  assert.match(move(write, { expectedExit: 1 }).verdict.reason, /assignment to imported binding item/);
});

test("a thrown reader exposes the cell even after startup fails", async () => {
  const source = "throw () => item; const item = /word/g; export { item };";
  const { entry, verdict } = move(source, { expectedExit: 1 });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  await assert.rejects(import(pathToFileURL(entry)), (read) => {
    assert.throws(read, ReferenceError);
    return true;
  });
});

const reader = "var box = {read: () => item}; ";
const marker = " var item = /tag/; export {box, aux, item};";

test("a literal RegExp construction cannot invoke a stored reader", async () => {
  const source = reader + "var aux = new RegExp('x');" + marker;
  const { entry, out, verdict } = move(source, { host: { builtins: ["ecmascript"] } });
  assert.equal(verdict.guarantee, "all_outcomes");
  for (const file of [entry, `${out}/entry.mjs`]) {
    const { box, aux, item } = await import(pathToFileURL(file));
    assert.equal(box.read(), item);
    assert.equal(item.source, "tag");
    assert.equal(aux.source, "x");
  }
});

test("evaluating a constructor argument can read the previous value", async () => {
  const source = reader + "var aux = new RegExp(box.read());" + marker;
  const { entry, verdict } = move(source, { host: { builtins: ["ecmascript"] }, expectedExit: 1 });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  const { aux, item } = await import(pathToFileURL(entry));
  assert.equal(aux.source, "(?:)");
  assert.notEqual(aux.source, new RegExp(item).source);
});

test("a throwing constructor can expose the reader before the write", async () => {
  const source = "function RegExp() { throw box; } " + reader + "var aux = new RegExp('x');" + marker;
  const { entry, verdict } = move(source, { host: { builtins: ["ecmascript"] }, expectedExit: 1 });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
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
    const { entry, out, verdict } = move(source, { host: { builtins: ["ecmascript"] } });
    assert.equal(verdict.guarantee, "all_outcomes");
    for (const file of [entry, `${out}/entry.mjs`]) {
      const { box, aux, item } = await import(pathToFileURL(file));
      assert.equal(box.read(), item);
      assert.deepEqual(item, expected);
      assert.equal(aux.source, "x");
    }
  }
});

test("factory arguments, side effects and changes to the callee can observe an early write", async () => {
  for (const [source, observe] of [
    [factory + reader + "var aux = build(box.read());" + marker, ({ aux }) => assert.equal(aux.source, "(?:)")],
    [
      "function build(s) { box.seen = box.read(); return new RegExp(s); } " + reader + invoke + marker,
      ({ box }) => assert.equal(box.seen, undefined),
    ],
    [factory + reader + "build = () => box.read();" + invoke + marker, ({ aux }) => assert.equal(aux, undefined)],
  ]) {
    const { entry, verdict } = move(source, { host: { builtins: ["ecmascript"] }, expectedExit: 1 });
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
    observe(await import(pathToFileURL(entry)));
  }
});

test("a shadowed factory constructor can throw the reader before initialization", async () => {
  const source = "function RegExp() { throw box; } " + factory + reader + invoke + marker;
  const { entry, verdict } = move(source, { host: { builtins: ["ecmascript"] }, expectedExit: 1 });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  await assert.rejects(import(pathToFileURL(entry)), (box) => {
    assert.equal(box.read(), undefined);
    return true;
  });
});
