import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../test_support/observe_module.mjs";
import {
  movedReadingEntry,
  movedLeaf,
  certifyMove,
  refuseSchedule,
  refuseStagedSchedule,
  stageMove,
  standardBuiltins,
} from "../../check_move.mjs";

const twoHop = path.join(import.meta.dirname, "../../fixtures", "two_hop_member_read");
const host = path.join(import.meta.dirname, "../../fixtures", "computed_initializer", "host.mjs");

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
const stableSet = standardBuiltins;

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

const computedTable = "const table = { first: '__proto__', second: 'two' };";
const keyIndex = "const index = { [table.first]: 'first', [table.second]: 'second' };";

test("refuse computed keys after a write invalidates the own string fact", () => {
  const source = `${computedTable} report(0); table.first = 'changed'; ${keyIndex} export { index };`;
  refuseSchedule(source, [0, 3], movedLeaf);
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

const readerClass = "class Reader { static mode() { return 'reader'; } read() { return table.second; } }";
const childClass = "class Child extends Reader { constructor() { super(); } }";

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

const unrelated = Array.from({ length: 32 }, (_, i) => `const unused${i} = ${i};`).join("\n");
const records = `report(0);
  const left = { label: "start" };
  const right = { label: "end" };
  ${unrelated}`;
const readBoth = "const chosen = [[left.label, right.label]]; export { chosen };";

test("refuse to move the array ahead of a write to a record it reads", () => {
  const source = `${records} right.label = "changed"; ${readBoth}`;
  refuseSchedule(source, [1, 2, 36], movedLeaf);
});
