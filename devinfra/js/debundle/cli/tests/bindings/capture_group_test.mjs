import assert from "node:assert/strict";
import { copyFileSync, existsSync, mkdtempSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { certifyStartup, strictRefusal } from "../../check_move.mjs";
import { observeModule } from "../../../testing/observe_module.mjs";
import { stageExistingSelectorSpec, stageSelectorSpec } from "./spec_helpers.mjs";

function stage(source, members, host) {
  return stageSelectorSpec(source, [{ id: "moved", members }], { host });
}

function refuse(source, members) {
  const verdict = strictRefusal(stage(source, members).args);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  return verdict;
}

// A moved function may capture a binding declared after it. The checker
// rotates the capturer past the captured declaration's initializer, which
// needs both to run without throwing from the states between them.
const effect = '!(function () { globalThis.seen = "prologue"; })();';

const gathered = 'var first = () => second(); var middle = [1]; var second = () => "v";';

test("move a capturer that stays in order, gathered past an unrequested var", () => {
  const staged = stage(`${gathered} export const result = [first(), middle];`, ["first", "second"]);
  const { entry, out } = staged;
  certifyStartup(staged.args);
  assert.ok(existsSync(path.join(out, "main", "moved.mjs")));
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: { result: ["v", [1]] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

test("certify the gathered var pair with a local reader of the retained array", () => {
  const staged = stage(`${gathered} export const result = [first(), middle[0]];`, ["first", "second"]);
  const { entry, out } = staged;
  certifyStartup(staged.args);
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: { result: ["v", 1] } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

for (const [label, input, members] of [
  [
    // The entry calls `first` before `second` exists; in the split it would not throw.
    "a capturer whose captured var an unmoved call reads before its initialization",
    `${effect} var first = () => second(); try { first(); } catch { console.log("early"); } var second = () => "v";`,
    ["first", "second"],
  ],
  [
    // In the split the moved initializer runs first, so the crossed call's
    // write would survive and `first()` would throw.
    "a captured var a crossed call writes before its declaration",
    `${effect} var first = () => second(); var setter = () => { second = 1; }; setter(); var second = () => "v"; console.log(first());`,
    ["first", "setter", "second"],
  ],
]) {
  test(`refuse ${label}`, () => {
    refuse(input, members);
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
    refuse(input, ["Reader", "table"]);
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
  const staged = stage(dependentObservers('trace += "begin";'), ["inspect", "wrap", "offset", "apply"]);
  const { entry, out } = staged;
  certifyStartup(staged.args);
  assert.ok(existsSync(path.join(out, "main", "moved.mjs")));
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
    const staged = stage(dependentObservers(interaction), ["inspect", "wrap", "offset", "apply"]);
    const { entry } = staged;
    const verdict = strictRefusal(staged.args);
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
    if (interaction === "wrap(4);") assert.deepEqual(observeModule(entry), { output: "", error: "ReferenceError" });
  });
}

const mixedCaptureFixture = path.join(import.meta.dirname, "../../fixtures", "prefix_and_crossed_capture");
const mixedCaptureEntry = path.join(mixedCaptureFixture, "entry.mjs");

test("advance an initializer with deferred readers in the prefix and crossed window", () => {
  const staged = stageExistingSelectorSpec(mixedCaptureEntry, [{ id: "worker", members: ["observer", "helper"] }]);
  const { out } = staged;
  certifyStartup(staged.args);
  assert.ok(existsSync(path.join(out, "main", "worker.mjs")));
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
    const staged = stage(input, ["observer", "helper"]);
    const { entry } = staged;
    const verdict = strictRefusal(staged.args);
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
    if (interaction === "retained(4);") await assert.rejects(import(entry), { name: "TypeError", trace: "begin" });
  });
}

function stageReaders(between, host) {
  const source = `const read = () => value;
    ${between}
    const sample = () => value;
    const value = 7;
    export { read, sample };`;
  return stage(source, ["sample", "value"], host);
}

test("certify moving two readers of a binding ahead of it", async () => {
  const staged = stageReaders("");
  const { entry, out } = staged;
  certifyStartup(staged.args);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const { read, sample } = await import(file);
    assert.deepEqual([read(), sample()], [7, 7]);
  }
});

test("refuse to advance the binding across a call to the retained reader", () => {
  const staged = stageReaders("read();", { builtins: ["ecmascript"] });
  const { entry } = staged;
  const verdict = strictRefusal(staged.args);
  assert.equal(observeModule(entry).error, "ReferenceError");
  assert.equal(verdict.refusal.operation, 1);
});

test("the deferred reader returns the moved function, not a same-valued twin", async () => {
  const staged = stage(
    `const read = () => helper;
     export let trace = "start";
     trace += " end";
     const helper = () => 7;
     const twin = () => 7;
     export { read, helper, twin };`,
    ["read", "helper"]
  );
  const { entry, out } = staged;
  certifyStartup(staged.args);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const { read, helper, twin, trace } = await import(file);
    assert.equal(trace, "start end");
    assert.equal(helper(), twin());
    assert.notEqual(helper, twin);
    assert.equal(read(), helper);
  }
});

test("an alias can force the deferred lexical read before initialization", async () => {
  const staged = stage(
    `const read = () => helper;
     const alias = read;
     alias();
     const helper = () => 7;
     export { read, helper };`,
    ["read", "helper"]
  );
  const { entry } = staged;
  await assert.rejects(import(entry), ReferenceError);
  const verdict = strictRefusal(staged.args);
  assert.equal(verdict.refusal.operation, 1);
});

test("the append cannot cross an initializer that writes the same cell", async () => {
  const staged = stage(
    `export let trace = "start";
     trace += " first";
     export const read = (trace += " second", () => trace);`,
    ["trace", "read"]
  );
  const { entry } = staged;
  assert.equal((await import(entry)).read(), "start first second");
  const verdict = strictRefusal(staged.args);
  assert.equal(verdict.refusal.operation, 1);
});

test("an append to a numeric binding crosses an independent closure", () => {
  const staged = stage('export let trace = 1; trace += " end"; export const helper = () => 7;', ["helper"]);
  const { entry, out } = staged;
  assert.deepEqual(observeModule(entry).exports, { trace: "1 end" });
  certifyStartup(staged.args);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")).exports, { trace: "1 end" });
});

test("a lexical string initializer after the append cannot discharge its TDZ", async () => {
  const staged = stage('trace += " end"; export const helper = () => 7; export let trace = "start";', ["helper"]);
  const { entry } = staged;
  await assert.rejects(import(entry), ReferenceError);
  const verdict = strictRefusal(staged.args);
  assert.notEqual(verdict.guarantee, "all_outcomes");
});
