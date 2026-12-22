import assert from "node:assert/strict";
import { copyFileSync, existsSync, mkdtempSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import {
  movedLeaf,
  certifyMove,
  previewAfterRefusal,
  previewMove,
  refuseMove,
  stageMove,
  strictRefusal,
} from "../../check_move.mjs";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const readersLeaf = { target: "readers.mjs", importOrder: [], imports: { "entry.mjs": ["readers.mjs"] } };

// A moved function may capture a binding declared after it. The checker
// rotates the capturer past the captured declaration's initializer, which
// needs both to run without throwing from the states between them.
const effect = '!(function () { globalThis.seen = "prologue"; })();';

const globalWrite = { level: "up-to-stop", stop: "globalThis" };

for (const [label, input, units] of [
  [
    "a const capturer and its captured const ahead of an effect",
    `${effect} const first = () => second(); const second = () => "v"; console.log(first());`,
    [1, 2],
  ],
  [
    "a var capturer and its captured var ahead of an effect",
    `${effect} var first = () => second(); var second = () => "v"; console.log(first());`,
    [1, 2],
  ],
  [
    "a var list whose first declarator captures the second, ahead of an effect",
    `${effect} var first = () => second(), second = () => "v"; console.log(first());`,
    [1, 2],
  ],
  [
    "a capturer gathered past an unrequested const, ahead of an effect",
    `${effect} const first = () => second(); const middle = [1]; const second = () => "v"; console.log(first(), middle);`,
    [1, 3],
  ],
  [
    "a var capturer gathered past an unrequested var, ahead of an effect",
    `${effect} var first = () => second(); var middle = [1]; var second = () => "v"; console.log(first(), middle);`,
    [1, 3],
  ],
]) {
  test(`move ${label}`, () => {
    const { entry, operation, out } = stageMove(input, units, movedLeaf);
    const verdict = previewAfterRefusal([entry, operation, out], globalWrite);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  });
}

const gathered = 'var first = () => second(); var middle = [1]; var second = () => "v";';

test("move a capturer that stays in order, gathered past an unrequested var", () => {
  const { entry, operation, out } = stageMove(
    `${gathered} export const result = [first(), middle];`,
    [0, 2],
    movedLeaf
  );
  certifyMove(entry, operation, out);
  assert.ok(existsSync(path.join(out, "moved.mjs")));
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: { result: ["v", [1]] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

test("certify the gathered var pair with a local reader of the retained array", () => {
  const { entry, operation, out } = stageMove(
    `${gathered} export const result = [first(), middle[0]];`,
    [0, 2],
    movedLeaf
  );
  certifyMove(entry, operation, out);
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: { result: ["v", 1] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

for (const [label, input, units, reason] of [
  [
    // The entry calls `first` before `second` exists; in the split it would not throw.
    "a capturer whose captured var an unmoved call reads before its initialization",
    `${effect} var first = () => second(); try { first(); } catch { console.log("early"); } var second = () => "v";`,
    [1, 3],
    /moved region/,
  ],
  [
    // In the split the moved initializer runs first, so the crossed call's
    // write would survive and `first()` would throw.
    "a captured var a crossed call writes before its declaration",
    `${effect} var first = () => second(); var setter = () => { second = 1; }; setter(); var second = () => "v"; console.log(first());`,
    [1, 2, 4],
    /moved region/,
  ],
]) {
  test(`refuse ${label}`, () => {
    assert.match(refuseMove(input, units, movedLeaf).reason, reason);
  });
}

for (const [label, observer, pivot, observation] of [
  [
    "a class method constructing a later class",
    "class Reader { make() { return new Item(); } }",
    "class Item { value = 17; }",
    "const item = new Reader().make(); console.log(item instanceof Item, item.value, Reader.name);",
  ],
  [
    "an arrow calling a later helper",
    "const reader = (n) => helper(n);",
    "const helper = (n) => n + 7;",
    "console.log(reader(10), reader.name, helper.name);",
  ],
]) {
  test(`move the initializer captured by ${label} across an independent effect`, () => {
    const { entry, emitted } = previewMove(
      `${observer} ${effect} ${pivot} ${observation}`,
      [0, 2],
      movedLeaf,
      globalWrite
    );
    const original = observeModule(entry);
    assert.match(original.output, /17/);
    assert.deepEqual(observeModule(emitted), original);
  });
}

for (const [label, effects] of [
  ["an early construction", ["new Reader().make();"]],
  ["an opaque hand-off", ["register(Reader);"]],
  ["an alias whose method reads the captured cell", ["const alias = Reader;", "new alias().make();"]],
  ["a property write through the captured object", ["new Reader().make().value = 3;"]],
]) {
  test(`refuse to advance initialization across ${label}`, () => {
    const observer = "class Reader { make() { return table; } }";
    const pivot = "const table = { value: 17 };";
    const input = [observer, ...effects, pivot, "export { Reader, table };"].join("\n");
    const verdict = refuseMove(input, [0, effects.length + 1], movedLeaf);
    assert.match(verdict.reason, /moved region|TDZ/);
  });
}

function dependentObservers(interaction) {
  return [
    "const inspect = (n) => apply(n) + offset();",
    "const wrap = (n) => inspect(n);",
    "const offset = () => 3;",
    'export let trace = "";',
    interaction,
    "const apply = (n) => n * 2;",
    'trace += " " + wrap(4);',
  ].join("\n");
}

test("keep two deferred observers in order while advancing their captured initializer", () => {
  const { entry, operation, out } = stageMove(dependentObservers('trace += "begin";'), [0, 1, 2, 5], movedLeaf);
  certifyMove(entry, operation, out);
  assert.ok(existsSync(path.join(out, "moved.mjs")));
  const observed = observeModule(entry);
  assert.deepEqual(observed, { output: "", exports: { trace: "begin 11" } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observed);
});

for (const [label, interaction] of [
  ["an early call through the second observer", "wrap(4);"],
  ["an opaque hand-off of the second observer", "register(wrap);"],
  ["an escape through a property", "globalThis.reader = wrap;"],
]) {
  test(`refuse to advance the initializer across ${label}`, () => {
    const { entry, operation, out } = stageMove(dependentObservers(interaction), [0, 1, 2, 5], movedLeaf);
    const verdict = strictRefusal([entry, operation, out]);
    assert.match(verdict.reason, /moved region/);
    if (interaction === "wrap(4);") assert.deepEqual(observeModule(entry), { output: "", error: "ReferenceError" });
  });
}

const mixedCaptureFixture = path.join(import.meta.dirname, "../../fixtures", "prefix_and_crossed_capture");
const mixedCaptureEntry = path.join(mixedCaptureFixture, "entry.mjs");
const mixedCaptureOperations = path.join(mixedCaptureFixture, "operations.json");

test("advance an initializer with deferred readers in the prefix and crossed window", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "nested-captures-"));
  const out = path.join(root, "out");
  certifyMove(mixedCaptureEntry, mixedCaptureOperations, out);
  const [{ target }] = JSON.parse(readFileSync(mixedCaptureOperations, "utf8"));
  assert.ok(existsSync(path.join(out, target)));
  const consumer = path.join(mixedCaptureFixture, "consumer.mjs");
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  const original = observeModule(consumer);
  assert.deepEqual(original, { output: "16 8 helper\n", exports: {} });
  for (const entry of [mixedCaptureEntry, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(entry).exports, { trace: "begin middle" });
  }
  assert.deepEqual(observeModule(emittedConsumer), original);
});

for (const [label, interaction] of [
  ["an early call through the retained observer", "retained(4);"],
  ["an opaque hand-off of the prefix observer", "register(observer);"],
]) {
  test(`refuse to advance an initializer across ${label}`, async () => {
    const middle =
      interaction === "retained(4);"
        ? "try { retained(4); } catch (error) { error.trace = trace; throw error; }"
        : interaction;
    const input = readFileSync(mixedCaptureEntry, "utf8").replace('trace += " middle";', middle);
    const [{ units }] = JSON.parse(readFileSync(mixedCaptureOperations, "utf8"));
    const { entry, operation, out } = stageMove(input, units, movedLeaf);
    const verdict = strictRefusal([entry, operation, out]);
    assert.match(verdict.reason, /moved region/);
    if (interaction === "retained(4);") await assert.rejects(import(entry), { name: "TypeError", trace: "begin" });
  });
}

function stageReaders(between) {
  const source = `const read = () => value;
    ${between}
    const sample = () => value;
    const value = 7;
    export { read, sample };`;
  return stageMove(source, between ? [2, 3] : [1, 2], readersLeaf);
}

test("a deferred reader allows checked exchanges even when the group rotation only proves endings", () => {
  const { entry, operation, out } = stageReaders("const keys = new WeakSet([]);");
  const verdict = strictRefusal(["--host-promise", "ecmascript", entry, operation, out]);
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.guarantee, "up-to-stop");
  assert.match(verdict.reason, /startup requires all-outcomes equivalence/);
  assert.deepEqual(verdict.guarantees, [{ operation: 1, coverage: "covered", level: "up-to-stop" }]);
});

test("certify both readers without the constructor crossing", async () => {
  const { entry, operation, out } = stageReaders("");
  certifyMove(entry, operation, out);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const { read, sample } = await import(file);
    assert.deepEqual([read(), sample()], [7, 7]);
  }
});

test("refuse to advance the binding across a call to the retained reader", () => {
  const { entry, operation, out } = stageReaders("read();");
  const verdict = strictRefusal(["--host-promise", "ecmascript", entry, operation, out]);
  assert.equal(observeModule(entry).error, "ReferenceError");
  assert.equal(verdict.refusal.operation, 1);
});

test("the deferred reader returns the moved function, not a same-valued twin", async () => {
  const { entry, operation, out } = stageMove(
    `const read = () => helper;
     export let trace = "start";
     trace += " end";
     const helper = () => 7;
     const twin = () => 7;
     export { read, helper, twin };`,
    [0, 3],
    movedLeaf
  );
  certifyMove(entry, operation, out);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const { read, helper, twin, trace } = await import(file);
    assert.equal(trace, "start end");
    assert.equal(helper(), twin());
    assert.notEqual(helper, twin);
    assert.equal(read(), helper);
  }
});

test("an alias can force the deferred lexical read before initialization", async () => {
  const { entry, operation, out } = stageMove(
    `const read = () => helper;
     const alias = read;
     alias();
     const helper = () => 7;
     export { read, helper };`,
    [0, 3],
    movedLeaf
  );
  await assert.rejects(import(entry), ReferenceError);
  const verdict = strictRefusal([entry, operation, out]);
  assert.equal(verdict.refusal.operation, 1);
});

test("the append cannot cross an initializer that writes the same cell", async () => {
  const { entry, operation, out } = stageMove(
    `export let trace = "start";
     trace += " first";
     export const read = (trace += " second", () => trace);`,
    [0, 2],
    movedLeaf
  );
  assert.equal((await import(entry)).read(), "start first second");
  const verdict = strictRefusal([entry, operation, out]);
  assert.equal(verdict.refusal.operation, 1);
});

test("a numeric binding does not justify projecting a string append", () => {
  const { entry, operation, out } = stageMove(
    'export let trace = 1; trace += " end"; export const helper = () => 7;',
    [2],
    movedLeaf
  );
  assert.deepEqual(observeModule(entry).exports, { trace: "1 end" });
  const verdict = strictRefusal([entry, operation, out]);
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.guarantee, "up-to-stop");
});

test("a lexical string initializer after the append cannot discharge its TDZ", async () => {
  const { entry, operation, out } = stageMove(
    'trace += " end"; export const helper = () => 7; export let trace = "start";',
    [1],
    movedLeaf
  );
  await assert.rejects(import(entry), ReferenceError);
  const verdict = strictRefusal([entry, operation, out]);
  assert.notEqual(verdict.guarantee, "all-outcomes");
});
