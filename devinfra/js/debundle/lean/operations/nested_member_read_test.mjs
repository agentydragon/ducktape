import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";
import { checkMove, stageMove } from "./check_move.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "nested_member_read");
const twoHop = path.join(import.meta.dirname, "fixtures", "two_hop_member_read");
const host = path.join(import.meta.dirname, "fixtures", "computed_initializer", "host.mjs");

function run(args, expectedExit, flags = ["--placement-only"]) {
  const result = spawnSync(process.env.OPERATIONS, [...flags, ...args], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return JSON.parse(result.stdout);
}

test("move object and array literals reading record properties ahead of a host call", () => {
  const out = path.join(process.env.TEST_TMPDIR, "nested-member-read");
  const verdict = run([path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out], 0);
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
  const verdict = run([input, path.join(twoHop, "operations.json"), out], 0);
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.guarantees, [{ operation: 1, level: "up-to-stop", coverage: "covered" }]);
  const labels = ["plain", "loud"];
  const original = observeModule(input);
  assert.deepEqual(original, { output: "", exports: { labels, setup: [1] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  assert.deepEqual(observeModule(path.join(out, "early.mjs")), { output: "", exports: { labels } });
});

test("move reads through three and four own descriptors", () => {
  const fixture = path.join(import.meta.dirname, "fixtures", "deep_member_read");
  const input = path.join(fixture, "entry.mjs");
  const out = path.join(process.env.TEST_TMPDIR, "deep-member-read");
  const verdict = run([input, path.join(fixture, "operations.json"), out], 0);
  assert.deepEqual(verdict.guarantees, [{ operation: 1, level: "up-to-stop", coverage: "covered" }]);
  const original = observeModule(input);
  assert.deepEqual(original, { output: "", exports: { setup: [1], values: ["ready", 8] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

test("exchange a deep primitive read with a literal at every evaluator fuel", () => {
  const source = `const catalog = { ui: { button: { size: 8 } } };
    const first = 1; const size = catalog.ui.button.size; export { first, size };`;
  const { entry, operation, out } = stageMove(source, [0, 2]);
  const verdict = run([entry, operation, out], 0, []);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
});

test("refuse a deep read whose intermediate getter has effects", () => {
  const source = `const catalog = { theme: { get button() { report("read"); return { size: 8 }; } } };
    report("setup"); const sizes = [catalog.theme.button.size]; export { sizes };`;
  const { entry, operation, out } = stageMove(source, [0, 2]);
  assert.deepEqual(observeModule(entry, host), { output: '["setup"]\n["read"]\n', exports: { sizes: [8] } });
  assert.equal(run([entry, operation, out], 1).status, "rejected");
  assert.equal(existsSync(out), false);
});

test("refuse a deep read moved ahead of an aliased descendant write", () => {
  const source = `const catalog = { theme: { button: { size: 8 } } };
    const alias = catalog.theme.button; alias.size = 9;
    const sizes = [catalog.theme.button.size]; export { sizes };`;
  const { entry, operation, out } = stageMove(source, [0, 3]);
  assert.deepEqual(observeModule(entry), { output: "", exports: { sizes: [9] } });
  assert.equal(run([entry, operation, out], 1).status, "rejected");
  assert.equal(existsSync(out), false);
});

test("move a two-hop const read across an opaque call preceding the record", () => {
  const input = path.join(twoHop, "opaque_prefix.mjs");
  const operation = path.join(twoHop, "opaque_prefix.json");
  const out = path.join(process.env.TEST_TMPDIR, "two-hop-opaque-prefix");
  const verdict = run([input, operation, out], 0);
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
  const { entry, operation, out } = stageMove(source, [1, 2]);
  // The caught throw lets startup complete. The exchange is still only up-to-stop.
  const strict = run([entry, operation, out], 1, []);
  assert.equal(strict.status, "rejected");
  assert.equal(strict.reference.end, "normal");
  assert.deepEqual(strict.guarantees, [{ operation: 1, level: "up-to-stop", coverage: "covered" }]);
  assert.equal(strict.reason, "startup requires all-outcomes equivalence; the final layout proves up-to-stop");
  assert.equal(strict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);

  const preview = out + "-preview";
  const verdict = run([entry, operation, preview], 0, ["--placement-only"]);
  assert.equal(verdict.mode, "placement-only");
  assert.equal(verdict.certificateStartup, undefined);
  assert.deepEqual(verdict.guarantees, strict.guarantees);
  assert.equal(verdict.reference.end, "normal");
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: { labels: ["ready"] } });
  assert.deepEqual(observeModule(path.join(preview, "entry.mjs")), original);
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
    assert.equal(checkMove(source, [1, 2], 0).status, "accepted");
  });
}

// Moving the literal ahead of the write would read 2 instead of 3.
test("refuse a nested read after a write to the record", () => {
  const source = `report(0); ${record} sizes.large = 3; var chosen = { pick: sizes.large }; export { chosen };`;
  assert.match(checkMove(source, [1, 3], 1).reason, /unit 3 is not a local allocating declaration/);
});

test("refuse a nested array read ahead of a write to the record", () => {
  const source = `report(0); ${record} sizes.large = 3; const chosen = [[sizes.small, [sizes.large]]]; export { chosen };`;
  assert.equal(checkMove(source, [1, 3], 1).status, "rejected");
});

test("refuse a second hop on a Number, whose prototype the host may change", () => {
  const source = `report(0); ${record} var chosen = { pick: sizes.large.value }; export { chosen };`;
  assert.equal(checkMove(source, [1, 2], 1).status, "rejected");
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
    assert.equal(checkMove(source, [0, between ? 3 : 2], 1).status, "rejected");
  });
}

test("refuse to move a two-hop read ahead of a call that mutates the child", () => {
  const input = path.join(twoHop, "mutation.mjs");
  const out = path.join(process.env.TEST_TMPDIR, "two-hop-mutated");
  const verdict = run([input, path.join(twoHop, "mutation.json"), out], 1);
  assert.match(verdict.reason, /unit 2 is not a local allocating declaration/);
  assert.equal(existsSync(out), false);
  assert.deepEqual(observeModule(input, path.join(twoHop, "mutating_host.mjs")), {
    output: "",
    exports: { labels: ["changed"] },
  });
});

test("refuse an inherited property on the child", () => {
  const source = `${variants} report("setup"); const labels = ['plain', variants.large.toString]; export { labels };`;
  assert.equal(checkMove(source, [0, 2], 1).status, "rejected");
});

const setInput = "const table = { small: 's', large: 'l' };";
const construct = "const seen = new Set([table.small, table.large]);";
const choose = "const chosen = [[table.large]]; export { chosen };";
const stableSet = ["--host-promise", "ecmascript"];

test("keep own data facts across a retained intrinsic Set constructor", () => {
  const { entry, operation, out } = stageMove(`${setInput} ${construct} ${choose}`, [0, 2]);
  const verdict = run([...stableSet, entry, operation, out], 0);
  assert.equal(verdict.status, "accepted");
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: { chosen: [["l"]] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

test("a replacement constructor receives the original primitive array and cannot reach the table", () => {
  const source = `function describe() { return table.large; } ${setInput} ${construct} ${choose}`;
  const { entry, operation, out } = stageMove(source, [1, 3]);
  const preload = path.join(path.dirname(entry), "replacement.mjs");
  writeFileSync(
    preload,
    `const NativeSet = Set;
     Object.defineProperty(globalThis, 'Set', { configurable: true, get() {
       console.log('lookup');
       return class extends NativeSet { constructor(input) { super(input); console.log(JSON.stringify(input)); } };
     } });`
  );
  assert.equal(run([entry, operation, out], 0).status, "accepted");
  const original = observeModule(entry, preload);
  assert.deepEqual(original, { output: 'lookup\n["s","l"]\n', exports: { chosen: [["l"]] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), preload), original);
});

test("an unrestricted Set can invoke an escaped callback that changes the record", () => {
  const source = `register(() => { table.large = 'changed'; }); ${setInput} ${construct} ${choose}`;
  const { entry, operation, out } = stageMove(source, [1, 3]);
  const preload = path.join(path.dirname(entry), "replacement.mjs");
  writeFileSync(
    preload,
    `let callback;
    globalThis.register = f => { callback = f; };
    globalThis.Set = class extends Set { constructor(input) { super(input); callback?.(); } };`
  );
  assert.deepEqual(observeModule(entry, preload), { output: "", exports: { chosen: [["changed"]] } });
  assert.equal(run([entry, operation, out], 1).status, "rejected");
});

test("a promised Set retains the effect of an input getter", () => {
  const source = `const table = { get small() { this.large = 'changed'; }, large: 'l' }; ${construct} ${choose}`;
  assert.equal(checkMove(source, [0, 2], 1, stableSet).status, "rejected");
});

test("forget the record after its data descriptor is replaced following a promised Set", () => {
  const source = `${setInput} ${construct} Object.defineProperty(table, 'large', { get() { return 'changed'; } }); ${choose}`;
  assert.equal(checkMove(source, [0, 3], 1, stableSet).status, "rejected");
});

const flatTable = "const table = { first: 'one', second: 'two' };";
const readRows = "const rows = [[table.first], [table.second]]; export { rows };";

test("a nested own read crosses a host call isolated from the table", () => {
  const { entry, operation, out } = stageMove(`${flatTable} report(0); ${readRows}`, [0, 2]);
  const verdict = run([entry, operation, out], 0);
  assert.equal(verdict.status, "accepted");
  const original = observeModule(entry, host);
  assert.deepEqual(original, { output: "[0]\n", exports: { rows: [["one"], ["two"]] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

const computedTable = "const table = { first: '__proto__', second: 'two' };";
const keyIndex = "const index = { [table.first]: 'first', [table.second]: 'second' };";

test("keep record facts through a retained object with computed own string keys", () => {
  const source = `${computedTable} ${keyIndex} report(0); ${readRows} export { index };`;
  const { entry, operation, out } = stageMove(source, [0, 3]);
  assert.equal(run([entry, operation, out], 0).status, "accepted");
  const original = observeModule(entry, host);
  assert.deepEqual(original, {
    output: "[0]\n",
    exports: { index: { ["__proto__"]: "first", two: "second" }, rows: [["__proto__"], ["two"]] },
  });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("refuse computed keys after a write invalidates the own string fact", () => {
  const source = `${computedTable} report(0); table.first = 'changed'; ${keyIndex} export { index };`;
  assert.equal(checkMove(source, [0, 3], 1).status, "rejected");
});

test("a hoisted reader outside the host call's reach does not invalidate the table fact", () => {
  const source = `function describe() { return table.first; } ${flatTable} report(0); ${readRows}`;
  const { entry, operation, out } = stageMove(source, [1, 3]);
  assert.equal(run([entry, operation, out], 0).status, "accepted");
  const original = observeModule(entry, host);
  assert.deepEqual(original, { output: "[0]\n", exports: { rows: [["one"], ["two"]] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("a host call can invoke an escaped closure that changes the table", () => {
  const source = `${flatTable} remember(() => { table.second = "changed"; }); notify(); ${readRows}`;
  const { entry, operation, out } = stageMove(source, [0, 3]);
  const preload = path.join(path.dirname(entry), "callback.mjs");
  writeFileSync(
    preload,
    "let saved; globalThis.remember = callback => { saved = callback; }; globalThis.notify = () => saved();"
  );
  assert.deepEqual(observeModule(entry, preload), { output: "", exports: { rows: [["one"], ["changed"]] } });
  assert.equal(run([entry, operation, out], 1).status, "rejected");
  assert.equal(existsSync(out), false);
});

test("a host call can reach the table through a closure installed at link time", () => {
  const source = `function change() { table.second = "changed"; } ${flatTable} report(change); ${readRows}`;
  const { entry, operation, out } = stageMove(source, [1, 3]);
  const preload = path.join(path.dirname(entry), "invoke.mjs");
  writeFileSync(preload, "globalThis.report = callback => callback();");
  assert.deepEqual(observeModule(entry, preload), { output: "", exports: { rows: [["one"], ["changed"]] } });
  const refusal = run([entry, operation, out], 1);
  assert.equal(refusal.refusal.scheduleFailure.obligationCode, "structural_non_local_allocation");
  assert.equal(existsSync(out), false);
});

test("creating a class with a deferred reader keeps the record inaccessible to a host call", () => {
  const source = `${flatTable}
    class Reader { read() { return table.second; } }
    report(0);
    ${readRows}
    export { Reader };`;
  const { entry, operation, out } = stageMove(source, [0, 3]);
  assert.equal(run([entry, operation, out], 0).status, "accepted");
  const original = observeModule(entry, host);
  assert.deepEqual(original, { output: "[0]\n", exports: { rows: [["one"], ["two"]] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

const readerClass = "class Reader { static mode() { return 'reader'; } read() { return table.second; } }";
const childClass = "class Child extends Reader { constructor() { super(); } }";

test("subclasses can read the base class's own prototype across calls isolated from the table", () => {
  const source = `${flatTable} ${readerClass} ${childClass}
    report(0); class OtherChild extends Reader {}
    report(1); ${readRows} export { Child, OtherChild };`;
  const { entry, operation, out } = stageMove(source, [0, 6]);
  assert.equal(run([entry, operation, out], 0).status, "accepted");
  const original = observeModule(entry, host);
  assert.deepEqual(original, { output: "[0]\n[1]\n", exports: { rows: [["one"], ["two"]] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

const fieldReaderClass = "class FieldReader { value = table.second; }";

test("retain both parent constructors when one has a deferred instance field", () => {
  const source = `${flatTable} ${readerClass} ${fieldReaderClass}
    report(0); class Child extends FieldReader {}
    class OtherChild extends Reader {}
    report(1); ${readRows}
    const values = [new Child().value, new OtherChild().read()];
    export { values };`;
  const { entry, operation, out } = stageMove(source, [0, 7]);
  assert.equal(run([entry, operation, out], 0).status, "accepted");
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
  const { entry, operation, out } = stageMove(source, [0, 4]);
  assert.deepEqual(observeModule(entry, host), { output: "[0]\n", exports: { rows: [["one"], ["changed"]] } });
  assert.equal(run([entry, operation, out], 1).status, "rejected");
  assert.equal(existsSync(out), false);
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
  const { entry, operation, out } = stageMove(source, [1, 4]);
  assert.equal(run([entry, operation, out], 0).status, "accepted");
  const original = observeModule(entry, host);
  assert.deepEqual(original, { output: "[0]\n", exports: { rows: [["one"], ["two"]], value: "two" } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("refuse to move a table read across a factory that invokes its callback", () => {
  const eager = factory.replace("return { guard", "read(); return { guard");
  const source = `${eager} ${flatTable}
    const action = makeAction(() => true, () => { table.second = "changed"; });
    report(0); ${readRows}`;
  const { entry, operation, out } = stageMove(source, [1, 4]);
  assert.deepEqual(observeModule(entry, host), { output: "[0]\n", exports: { rows: [["one"], ["changed"]] } });
  assert.equal(run([entry, operation, out], 1).status, "rejected");
  assert.equal(existsSync(out), false);
});

test("refuse to reuse the initial factory after its binding is replaced", () => {
  const source = `${factory} ${flatTable}
    makeAction = (guard, read) => { read(); return { guard }; };
    const action = makeAction(() => true, () => { table.second = "changed"; });
    report(0); ${readRows}`;
  const { entry, operation, out } = stageMove(source, [1, 5]);
  assert.deepEqual(observeModule(entry, host), { output: "[0]\n", exports: { rows: [["one"], ["changed"]] } });
  assert.equal(run([entry, operation, out], 1).status, "rejected");
  assert.equal(existsSync(out), false);
});

test("heritage cannot reuse a constructor fact after the binding is replaced", () => {
  const source = `${flatTable} ${readerClass}
    Reader = new Proxy(Reader, { get(target, key) {
      if (key === "prototype") table.second = "changed";
      return Reflect.get(target, key);
    } });
    ${childClass} report(0); ${readRows} export { Child };`;
  const { entry, operation, out } = stageMove(source, [0, 5]);
  assert.deepEqual(observeModule(entry, host), { output: "[0]\n", exports: { rows: [["one"], ["changed"]] } });
  assert.equal(run([entry, operation, out], 1).status, "rejected");
  assert.equal(existsSync(out), false);
});

test("a moved array can use more than 32 distinct record bindings", () => {
  const ids = Array.from({ length: 33 }, (_, i) => i + 1);
  const records = ids.map((i) => `const row${i} = { value: ${i} };`).join("\n");
  const values = ids.map((i) => `row${i}.value`).join(", ");
  const read = `const chosen = [[${values}]]; export { chosen };`;
  const source = `report(0); ${records} const gap = 0; ${read}`;
  const { entry, operation, out } = stageMove(source, [...ids, ids.length + 2]);
  run([entry, operation, out], 0);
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
  const { entry, operation, out } = stageMove(`${records} ${readBoth}`, [1, 2, 35]);
  const verdict = run([entry, operation, out], 0);
  assert.deepEqual(verdict.guarantees, [{ operation: 1, level: "up-to-stop", coverage: "after-stop" }]);
  const original = observeModule(entry, host);
  assert.deepEqual(original, { output: "[0]\n", exports: { chosen: [["start", "end"]] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
});

test("refuse to move the array ahead of a write to a record it reads", () => {
  const source = `${records} right.label = "changed"; ${readBoth}`;
  assert.equal(checkMove(source, [1, 2, 36], 1).status, "rejected");
});
