import assert from "node:assert/strict";
import { copyFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import {
  movedReadingEntry,
  movedLeaf,
  certifyMove,
  previewAfterRefusal,
  previewMove,
  refuseSchedule,
  refuseStagedSchedule,
  stageConsumer,
  stageMove,
} from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "nested_member_read");
const twoHop = path.join(import.meta.dirname, "../../fixtures", "two_hop_member_read");
const host = path.join(import.meta.dirname, "../../fixtures", "computed_initializer", "host.mjs");

test("move object and array literals reading record properties ahead of a host call", () => {
  const out = path.join(process.env.TEST_TMPDIR, "nested-member-read");
  const verdict = previewAfterRefusal([path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out], {
    level: "up-to-stop",
    stop: "report",
  });
  assert.equal(verdict.status, "accepted");
  const consumer = path.join(fixture, "consumer.mjs");
  const original = observeModule(consumer, host);
  assert.deepEqual(original, {
    output: '["props"]\n{"fontFamily":5,"roughness":1,"size":20} [1,5] 1 {"virgil":1,"excalifont":5}\n',
    exports: {},
  });
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  assert.deepEqual(observeModule(emittedConsumer, host), original);
});

test("move a const array reading two own data properties from a const record", () => {
  const input = path.join(twoHop, "entry.mjs");
  const out = path.join(process.env.TEST_TMPDIR, "two-hop-member-read");
  certifyMove(input, path.join(twoHop, "operations.json"), out);
  const labels = ["plain", "loud"];
  const original = observeModule(input);
  assert.deepEqual(original, { output: "", exports: { labels, setup: [1] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  assert.deepEqual(observeModule(path.join(out, "early.mjs")), { output: "", exports: { labels } });
});

test("move reads through three and four own descriptors", () => {
  const fixture = path.join(import.meta.dirname, "../../fixtures", "deep_member_read");
  const input = path.join(fixture, "entry.mjs");
  const out = path.join(process.env.TEST_TMPDIR, "deep-member-read");
  certifyMove(input, path.join(fixture, "operations.json"), out);
  const values = ["ready", 8];
  const original = observeModule(input);
  assert.deepEqual(original, { output: "", exports: { setup: [1], values } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  assert.deepEqual(observeModule(path.join(out, "early.mjs")), { output: "", exports: { values } });
});

test("refuse a nested getter that would write setup before initialization", () => {
  const source = `const setup = [1];
    const catalog = { theme: { get button() { setup[0] = 9; return { size: 8 }; } } };
    const values = [catalog.theme.button.size]; export { setup, values };`;
  const { entry, operation, out } = stageMove(source, [1, 2], movedReadingEntry);
  assert.deepEqual(observeModule(entry), { output: "", exports: { setup: [9], values: [8] } });
  refuseStagedSchedule([entry, operation, out]);
});

test("exchange a deep primitive read with a literal at every evaluator fuel", () => {
  const source = `const catalog = { ui: { button: { size: 8 } } };
    const first = 1; const size = catalog.ui.button.size; export { first, size };`;
  const { entry, operation, out } = stageMove(source, [0, 2], movedLeaf);
  certifyMove(entry, operation, out);
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: { first: 1, size: 8 } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

test("refuse a deep read whose intermediate getter has effects", () => {
  const source = `const catalog = { theme: { get button() { report("read"); return { size: 8 }; } } };
    report("setup"); const sizes = [catalog.theme.button.size]; export { sizes };`;
  const { entry, operation, out } = stageMove(source, [0, 2], movedLeaf);
  assert.deepEqual(observeModule(entry, host), { output: '["setup"]\n["read"]\n', exports: { sizes: [8] } });
  refuseStagedSchedule([entry, operation, out]);
});

test("refuse a deep read moved ahead of an aliased descendant write", () => {
  const source = `const catalog = { theme: { button: { size: 8 } } };
    const alias = catalog.theme.button; alias.size = 9;
    const sizes = [catalog.theme.button.size]; export { sizes };`;
  const { entry, operation, out } = stageMove(source, [0, 3], movedLeaf);
  assert.deepEqual(observeModule(entry), { output: "", exports: { sizes: [9] } });
  refuseStagedSchedule([entry, operation, out]);
});

test("move a two-hop const read across an opaque call preceding the record", () => {
  const input = path.join(twoHop, "opaque_prefix.mjs");
  const operation = path.join(twoHop, "opaque_prefix.json");
  const out = path.join(process.env.TEST_TMPDIR, "two-hop-opaque-prefix");
  const verdict = previewAfterRefusal([input, operation, out], { level: "up-to-stop", stop: "report" });
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.guarantees, [{ operation: 1, level: "up-to-stop", coverage: "after-stop" }]);
  const original = observeModule(input, host);
  assert.deepEqual(original, { output: "[0]\n", exports: { labels: ["ready"] } });
  assert.deepEqual(observeModule(path.join(out, "opaque_prefix.mjs"), host), original);
});

test("retain allocated cells after a local call catches a thrown value", () => {
  const source = `(() => { let n = 0; try { throw n; } catch (e) { return e; } })();
    const catalog = { active: { label: "ready" } };
    const labels = [catalog.active.label]; export { labels };`;
  const { entry, operation, out } = stageMove(source, [1, 2], movedLeaf);
  certifyMove(entry, operation, out);
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: { labels: ["ready"] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

const record = "var sizes = { small: 1, large: 2 };";

// Each case moves the record and the literal reading it past `report`.
for (const [name, [declaration, literal]] of Object.entries({
  "an object": [record, "{ pick: sizes.large, label: 'large' }"],
  "an array": [record, "[sizes.small, sizes.large]"],
  "a nested array": [record, "[[sizes.small, [], [sizes.large]], [sizes.small]]"],
  // String, boolean and null facts read beside boolean, null and undefined leaves.
  "a primitive-field": [
    "var sizes = { name: 'dark', strict: true, parent: null };",
    "{ name: sizes.name, strict: sizes.strict, parent: sizes.parent, off: false, none: null, gone: undefined }",
  ],
})) {
  test(`move ${name} literal reading a record past a host call`, () => {
    const source = `report(0); ${declaration} var chosen = ${literal}; export { chosen };`;
    const { entry, emitted } = previewMove(source, [1, 2], movedLeaf, { level: "up-to-stop", stop: "report" });
    const observe = (file) =>
      observeModule(
        stageConsumer(file, "export const chosen = api.chosen; export const keys = Object.keys(chosen);"),
        host
      );
    const original = observe(entry);
    assert.equal(original.output, "[0]\n");
    assert.ok(original.exports.chosen);
    if (name === "a primitive-field") assert.ok(original.exports.keys.includes("gone"));
    assert.deepEqual(observe(emitted), original);
  });
}

// Moving the literal ahead of the write would read 2 instead of 3.
test("refuse a nested read after a write to the record", () => {
  const source = `report(0); ${record} sizes.large = 3; var chosen = { pick: sizes.large }; export { chosen };`;
  refuseSchedule(source, [1, 3], movedLeaf);
});

test("refuse a nested array read ahead of a write to the record", () => {
  const source = `report(0); ${record} sizes.large = 3; const chosen = [[sizes.small, [sizes.large]]]; export { chosen };`;
  refuseSchedule(source, [1, 3], movedLeaf);
});

test("refuse a second hop on a Number, whose prototype the host may change", () => {
  const source = `report(0); ${record} var chosen = { pick: sizes.large.value }; export { chosen };`;
  refuseSchedule(source, [1, 2], movedLeaf);
});

const variants = "const variants = { large: { file: 'loud' } };";
const labels = "const labels = ['plain', variants.large.file]; export { labels };";

for (const [name, declaration, between] of [
  ["a write to the parent", variants, "variants.large = { file: 'other' };"],
  ["a write to the child", variants, "variants.large.file = 'other';"],
  ["a getter on the parent", "const variants = { get large() { report('get'); return { file: 'loud' }; } };", ""],
  ["a getter on the child", "const variants = { large: { get file() { report('get'); return 'loud'; } } };", ""],
  ["a missing own property", "const variants = { large: { other: 'loud' } };", ""],
]) {
  test(`refuse a two-hop read with ${name}`, () => {
    const source = `${declaration} report("setup"); ${between} ${labels}`;
    refuseSchedule(source, [0, between ? 3 : 2], movedLeaf);
  });
}

test("refuse to move a two-hop read ahead of a call that mutates the child", () => {
  const input = path.join(twoHop, "mutation.mjs");
  const out = path.join(process.env.TEST_TMPDIR, "two-hop-mutated");
  refuseStagedSchedule([input, path.join(twoHop, "mutation.json"), out]);
  assert.deepEqual(observeModule(input, path.join(twoHop, "mutating_host.mjs")), {
    output: "",
    exports: { labels: ["changed"] },
  });
});

test("refuse an inherited property on the child", () => {
  const source = `${variants} report("setup"); const labels = ['plain', variants.large.toString]; export { labels };`;
  refuseSchedule(source, [0, 2], movedLeaf);
});

const setInput = "const table = { small: 's', large: 'l' };";
const construct = "const seen = new Set([table.small, table.large]);";
const choose = "const chosen = [[table.large]]; export { chosen };";
const stableSet = ["--host-promise", "ecmascript"];

test("keep own data facts across a retained intrinsic Set constructor", () => {
  const { entry, operation, out } = stageMove(`${setInput} ${construct} ${choose} export { seen };`, [0, 2], movedLeaf);
  const verdict = previewAfterRefusal([...stableSet, entry, operation, out], { level: "up-to-stop" });
  assert.equal(verdict.status, "accepted");
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const consumer = stageConsumer(
      file,
      "export const chosen = api.chosen; export const values = [...Set.prototype.values.call(api.seen)];"
    );
    assert.deepEqual(observeModule(consumer), { output: "", exports: { chosen: [["l"]], values: ["s", "l"] } });
  }
});

test("a replacement constructor receives the original primitive array and cannot reach the table", () => {
  const source = `function describe() { return table.large; } ${setInput} ${construct} ${choose}`;
  const { entry, operation, out } = stageMove(source, [1, 3], movedLeaf);
  const preload = path.join(path.dirname(entry), "replacement.mjs");
  writeFileSync(
    preload,
    `const NativeSet = Set;
     Object.defineProperty(globalThis, 'Set', { configurable: true, get() {
       console.log('lookup');
       return class extends NativeSet { constructor(input) { super(input); console.log(JSON.stringify(input)); } };
     } });`
  );
  previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "Set" });
  const original = observeModule(entry, preload);
  assert.deepEqual(original, { output: 'lookup\n["s","l"]\n', exports: { chosen: [["l"]] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), preload), original);
});

test("an unrestricted Set can invoke an escaped callback that changes the record", () => {
  const source = `register(() => { table.large = 'changed'; }); ${setInput} ${construct} ${choose}`;
  const { entry, operation, out } = stageMove(source, [1, 3], movedLeaf);
  const preload = path.join(path.dirname(entry), "replacement.mjs");
  writeFileSync(
    preload,
    `let callback;
    globalThis.register = f => { callback = f; };
    globalThis.Set = class extends Set { constructor(input) { super(input); callback?.(); } };`
  );
  assert.deepEqual(observeModule(entry, preload), { output: "", exports: { chosen: [["changed"]] } });
  refuseStagedSchedule([entry, operation, out]);
});

test("a promised Set retains the effect of an input getter", () => {
  const source = `const table = { get small() { this.large = 'changed'; }, large: 'l' }; ${construct} ${choose}`;
  refuseSchedule(source, [0, 2], movedLeaf, stableSet);
});

test("forget the record after its data descriptor is replaced following a promised Set", () => {
  const source = `${setInput} ${construct} Object.defineProperty(table, 'large', { get() { return 'changed'; } }); ${choose}`;
  refuseSchedule(source, [0, 3], movedLeaf, stableSet);
});

const flatTable = "const table = { first: 'one', second: 'two' };";
const readRows = "const rows = [[table.first], [table.second]]; export { rows };";

test("a nested own read crosses a host call isolated from the table", () => {
  const { entry, operation, out } = stageMove(`${flatTable} report(0); ${readRows}`, [0, 2], movedLeaf);
  const verdict = previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "report" });
  assert.equal(verdict.status, "accepted");
  const original = observeModule(entry, host);
  assert.deepEqual(original, { output: "[0]\n", exports: { rows: [["one"], ["two"]] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

const computedTable = "const table = { first: '__proto__', second: 'two' };";
const keyIndex = "const index = { [table.first]: 'first', [table.second]: 'second' };";

test("keep record facts through a retained object with computed own string keys", () => {
  const source = `${computedTable} ${keyIndex} report(0); ${readRows} export { index };`;
  const { entry, operation, out } = stageMove(source, [0, 3], movedLeaf);
  previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "report" });
  const original = observeModule(entry, host);
  assert.deepEqual(original, {
    output: "[0]\n",
    exports: { index: { ["__proto__"]: "first", two: "second" }, rows: [["__proto__"], ["two"]] },
  });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("refuse computed keys after a write invalidates the own string fact", () => {
  const source = `${computedTable} report(0); table.first = 'changed'; ${keyIndex} export { index };`;
  refuseSchedule(source, [0, 3], movedLeaf);
});

test("a hoisted reader outside the host call's reach does not invalidate the table fact", () => {
  const source = `function describe() { return table.first; } ${flatTable} report(0); ${readRows}`;
  const { entry, operation, out } = stageMove(source, [1, 3], movedLeaf);
  previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "report" });
  const original = observeModule(entry, host);
  assert.deepEqual(original, { output: "[0]\n", exports: { rows: [["one"], ["two"]] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("a host call can invoke an escaped closure that changes the table", () => {
  const source = `${flatTable} remember(() => { table.second = "changed"; }); notify(); ${readRows}`;
  const { entry, operation, out } = stageMove(source, [0, 3], movedLeaf);
  const preload = path.join(path.dirname(entry), "callback.mjs");
  writeFileSync(
    preload,
    "let saved; globalThis.remember = callback => { saved = callback; }; globalThis.notify = () => saved();"
  );
  assert.deepEqual(observeModule(entry, preload), { output: "", exports: { rows: [["one"], ["changed"]] } });
  refuseStagedSchedule([entry, operation, out]);
});

test("a host call can reach the table through a closure installed at link time", () => {
  const source = `function change() { table.second = "changed"; } ${flatTable} report(change); ${readRows}`;
  const { entry, operation, out } = stageMove(source, [1, 3], movedLeaf);
  const preload = path.join(path.dirname(entry), "invoke.mjs");
  writeFileSync(preload, "globalThis.report = callback => callback();");
  assert.deepEqual(observeModule(entry, preload), { output: "", exports: { rows: [["one"], ["changed"]] } });
  refuseStagedSchedule([entry, operation, out]);
});

test("creating a class with a deferred reader keeps the record inaccessible to a host call", () => {
  const source = `${flatTable}
    class Reader { read() { return table.second; } }
    report(0);
    ${readRows}
    export { Reader };`;
  const { entry, operation, out } = stageMove(source, [0, 3], movedLeaf);
  previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "report" });
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const consumer = stageConsumer(file, "export const rows = api.rows; export const value = new api.Reader().read();");
    assert.deepEqual(observeModule(consumer, host), {
      output: "[0]\n",
      exports: { rows: [["one"], ["two"]], value: "two" },
    });
  }
});

const readerClass = "class Reader { static mode() { return 'reader'; } read() { return table.second; } }";
const childClass = "class Child extends Reader { constructor() { super(); } }";

test("carry a table read across three reports separated by declarations", () => {
  const source = `${flatTable} ${readerClass} report(0); ${childClass}
    report(1); class OtherChild extends Reader {} report(2); ${readRows} export { Child, OtherChild };`;
  const { entry, operation, out } = stageMove(source, [0, 7], movedLeaf);
  previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "report" });
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const consumer = stageConsumer(file, "export const rows = api.rows;");
    assert.deepEqual(observeModule(consumer, host), {
      output: "[0]\n[1]\n[2]\n",
      exports: { rows: [["one"], ["two"]] },
    });
  }
});

test("subclasses can read the base class's own prototype across calls isolated from the table", () => {
  const source = `${flatTable} ${readerClass} ${childClass}
    report(0); class OtherChild extends Reader {}
    report(1); ${readRows} export { Child, OtherChild };`;
  const { entry, operation, out } = stageMove(source, [0, 6], movedLeaf);
  previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "report" });
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const consumer = stageConsumer(
      file,
      "export const rows = api.rows; export const values = [new api.Child().read(), new api.OtherChild().read()];"
    );
    assert.deepEqual(observeModule(consumer, host), {
      output: "[0]\n[1]\n",
      exports: { rows: [["one"], ["two"]], values: ["two", "two"] },
    });
  }
});

const fieldReaderClass = "class FieldReader { value = table.second; }";

test("retain both parent constructors when one has a deferred instance field", () => {
  const source = `${flatTable} ${readerClass} ${fieldReaderClass}
    report(0); class Child extends FieldReader {}
    class OtherChild extends Reader {}
    report(1); ${readRows}
    const values = [new Child().value, new OtherChild().read()];
    export { values };`;
  const { entry, operation, out } = stageMove(source, [0, 7], movedLeaf);
  previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "report" });
  const original = observeModule(entry, host);
  assert.deepEqual(original, {
    output: "[0]\n[1]\n",
    exports: { rows: [["one"], ["two"]], values: ["two", "two"] },
  });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("refuse to move a read across an eager static field write", () => {
  const source = `${flatTable}
    class Reader { static value = (table.second = "changed"); }
    class Child extends Reader {}
    report(0); ${readRows} export { Child };`;
  const { entry, operation, out } = stageMove(source, [0, 4], movedLeaf);
  assert.deepEqual(observeModule(entry, host), { output: "[0]\n", exports: { rows: [["one"], ["changed"]] } });
  refuseStagedSchedule([entry, operation, out]);
});

const factory = `function makeAction(guard, read) {
  function run() { return guard() ? read() : null; }
  return { guard, run, readLater: () => read() };
}`;

test("retain table facts when a linked factory stores callbacks for later", () => {
  const source = `${factory} ${flatTable}
    const action = makeAction(() => true, () => table.second);
    report(0); ${readRows}
    const value = action.run();
    export { value };`;
  const { entry, operation, out } = stageMove(source, [1, 4], movedLeaf);
  previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "report" });
  const original = observeModule(entry, host);
  assert.deepEqual(original, { output: "[0]\n", exports: { rows: [["one"], ["two"]], value: "two" } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("carry both linked records past the factory call in one projected comparison", () => {
  const source = `${factory}
    const left = { text: "left" };
    const right = { text: "right" };
    const action = makeAction(() => left.text, () => right.text);
    report(0);
    const leftRows = [[left.text]];
    const rightRows = [[right.text]];
    const value = action.run();
    export { leftRows, rightRows, value };`;
  const { entry, operation, out } = stageMove(source, [1, 2, 5, 6], movedLeaf);
  previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "report" });
  const original = observeModule(entry, host);
  assert.deepEqual(original, {
    output: "[0]\n",
    exports: { leftRows: [["left"]], rightRows: [["right"]], value: "right" },
  });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("refuse both reads when an alias writes to one of the factory's two captured records", () => {
  const source = `${factory}
    const left = { text: "left" };
    const right = { text: "right" };
    const action = makeAction(() => left.text, () => right.text);
    const alias = right;
    alias.text = "changed";
    report(0);
    const leftRows = [[left.text]];
    const rightRows = [[right.text]];
    const value = action.run();
    export { leftRows, rightRows, value };`;
  const { entry, operation, out } = stageMove(source, [1, 2, 7, 8], movedLeaf);
  assert.deepEqual(observeModule(entry, host), {
    output: "[0]\n",
    exports: { leftRows: [["left"]], rightRows: [["changed"]], value: "changed" },
  });
  refuseStagedSchedule([entry, operation, out]);
});

test("refuse to move a table read across a factory that invokes its callback", () => {
  const eager = factory.replace("return { guard", "read(); return { guard");
  const source = `${eager} ${flatTable}
    const action = makeAction(() => true, () => { table.second = "changed"; });
    report(0); ${readRows}`;
  const { entry, operation, out } = stageMove(source, [1, 4], movedLeaf);
  assert.deepEqual(observeModule(entry, host), { output: "[0]\n", exports: { rows: [["one"], ["changed"]] } });
  refuseStagedSchedule([entry, operation, out]);
});

test("refuse to reuse the initial factory after its binding is replaced", () => {
  const source = `${factory} ${flatTable}
    makeAction = (guard, read) => { read(); return { guard }; };
    const action = makeAction(() => true, () => { table.second = "changed"; });
    report(0); ${readRows}`;
  const { entry, operation, out } = stageMove(source, [1, 5], movedLeaf);
  assert.deepEqual(observeModule(entry, host), { output: "[0]\n", exports: { rows: [["one"], ["changed"]] } });
  refuseStagedSchedule([entry, operation, out]);
});

test("heritage cannot reuse a constructor fact after the binding is replaced", () => {
  const source = `${flatTable} ${readerClass}
    Reader = new Proxy(Reader, { get(target, key) {
      if (key === "prototype") table.second = "changed";
      return Reflect.get(target, key);
    } });
    ${childClass} report(0); ${readRows} export { Child };`;
  const { entry, operation, out } = stageMove(source, [0, 5], movedLeaf);
  assert.deepEqual(observeModule(entry, host), { output: "[0]\n", exports: { rows: [["one"], ["changed"]] } });
  refuseStagedSchedule([entry, operation, out]);
});

test("a moved array can use more than 32 distinct record bindings", () => {
  const ids = Array.from({ length: 33 }, (_, i) => i + 1);
  const records = ids.map((i) => `const row${i} = { value: ${i} };`).join("\n");
  const values = ids.map((i) => `row${i}.value`).join(", ");
  const read = `const chosen = [[${values}]]; export { chosen };`;
  const source = `report(0); ${records} const gap = 0; ${read}`;
  const { entry, operation, out } = stageMove(source, [...ids, ids.length + 2], movedLeaf);
  previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "report" });
  const original = observeModule(entry, host);
  assert.deepEqual(original.exports, { chosen: [ids] });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

const unrelated = Array.from({ length: 32 }, (_, i) => `const unused${i} = ${i};`).join("\n");
const records = `report(0);
  const left = { label: "start" };
  const right = { label: "end" };
  ${unrelated}`;
const readBoth = "const chosen = [[left.label, right.label]]; export { chosen };";

test("retain both records needed by a moved array past unrelated declarations", () => {
  const { entry, operation, out } = stageMove(`${records} ${readBoth}`, [1, 2, 35], movedLeaf);
  const verdict = previewAfterRefusal([entry, operation, out], { level: "up-to-stop", stop: "report" });
  assert.deepEqual(verdict.guarantees, [{ operation: 1, level: "up-to-stop", coverage: "after-stop" }]);
  const original = observeModule(entry, host);
  assert.deepEqual(original, { output: "[0]\n", exports: { chosen: [["start", "end"]] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("refuse to move the array ahead of a write to a record it reads", () => {
  const source = `${records} right.label = "changed"; ${readBoth}`;
  refuseSchedule(source, [1, 2, 36], movedLeaf);
});
