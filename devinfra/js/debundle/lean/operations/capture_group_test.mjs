import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

// A moved function may capture a binding declared after it. The checker
// rotates the capturer past the captured declaration's initializer, which
// needs both to run without throwing from the states between them.
const effect = '!(function () { globalThis.seen = "prologue"; })();';

function runSplit(entry, ops, out, expectedExit, flags = ["--placement-only"]) {
  const run = spawnSync(process.env.OPERATIONS, [...flags, entry, ops, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return { entry, out, verdict: JSON.parse(run.stdout) };
}

function split(input, units, expectedExit) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "capture-group-"));
  const entry = path.join(root, "entry.mjs");
  const ops = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(entry, input);
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units }]));
  return runSplit(entry, ops, out, expectedExit);
}

for (const [label, input, units, expectedGuarantee = "up-to-stop"] of [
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
  [
    "a capturer that stays in order, gathered past an unrequested var",
    `var first = () => second(); var middle = [1]; var second = () => "v"; console.log(first(), middle);`,
    [0, 2],
    // The array and closure exchange exactly at each fuel bound.
    "all-outcomes",
  ],
]) {
  test(`move ${label}`, () => {
    const { entry, out, verdict } = split(input, units, 0);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "worker.mjs"]);
    assert.equal(verdict.guarantee, expectedGuarantee);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  });
}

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
    const { out, verdict } = split(input, units, 1);
    assert.match(verdict.reason, reason);
    assert.equal(existsSync(out), false);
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
    const { entry, out, verdict } = split(`${observer} ${effect} ${pivot} ${observation}`, [0, 2], 0);
    assert.equal(verdict.guarantee, "up-to-stop");
    const original = observeModule(entry);
    assert.match(original.output, /17/);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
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
    const { verdict, out } = split(
      [observer, ...effects, pivot, "export { Reader, table };"].join("\n"),
      [0, effects.length + 1],
      1
    );
    assert.match(verdict.reason, /moved region|TDZ/);
    assert.equal(existsSync(out), false);
  });
}

function dependentObservers(interaction) {
  return [
    "const inspect = (n) => apply(n) + offset();",
    "const wrap = (n) => inspect(n);",
    "const offset = () => 3;",
    interaction,
    "const apply = (n) => n * 2;",
    "console.log(wrap(4));",
  ].join("\n");
}

test("keep two deferred observers in order while advancing their captured initializer", () => {
  const { entry, out, verdict } = split(dependentObservers('console.log("begin");'), [0, 1, 2, 4], 0);
  assert.equal(verdict.guarantee, "up-to-stop");
  const observed = observeModule(entry);
  assert.deepEqual(observed, { output: "begin\n11\n", exports: {} });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observed);
});

for (const [label, interaction] of [
  ["an early call through the second observer", "wrap(4);"],
  ["an opaque hand-off of the second observer", "register(wrap);"],
  ["an escape through a property", "globalThis.reader = wrap;"],
]) {
  test(`refuse to advance the initializer across ${label}`, () => {
    const { entry, out, verdict } = split(dependentObservers(interaction), [0, 1, 2, 4], 1);
    assert.match(verdict.reason, /moved region/);
    assert.equal(existsSync(out), false);
    if (interaction === "wrap(4);") assert.deepEqual(observeModule(entry), { output: "", error: "ReferenceError" });
  });
}

const mixedCaptureFixture = path.join(import.meta.dirname, "fixtures", "prefix_and_crossed_capture");
const mixedCaptureEntry = path.join(mixedCaptureFixture, "entry.mjs");
const mixedCaptureOperations = path.join(mixedCaptureFixture, "operations.json");

test("advance an initializer with deferred readers in the prefix and crossed window", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "nested-captures-"));
  const { out, verdict } = runSplit(mixedCaptureEntry, mixedCaptureOperations, path.join(root, "out"), 0);
  assert.equal(verdict.guarantee, "up-to-stop");
  const consumer = path.join(mixedCaptureFixture, "consumer.mjs");
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  const original = observeModule(consumer);
  assert.deepEqual(original, { output: "begin\nmiddle\n16 8 helper\n", exports: {} });
  assert.deepEqual(observeModule(emittedConsumer), original);
});

for (const [label, interaction] of [
  ["an early call through the retained observer", "retained(4);"],
  ["an opaque hand-off of the prefix observer", "register(observer);"],
]) {
  test(`refuse to advance an initializer across ${label}`, () => {
    const input = readFileSync(mixedCaptureEntry, "utf8").replace('console.log("middle");', interaction);
    const [{ units }] = JSON.parse(readFileSync(mixedCaptureOperations, "utf8"));
    const { entry, out, verdict } = split(input, units, 1);
    assert.match(verdict.reason, /moved region/);
    assert.equal(existsSync(out), false);
    if (interaction === "retained(4);")
      assert.deepEqual(observeModule(entry), { output: "begin\n", error: "TypeError" });
  });
}

function splitReaders(between, expectedExit) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "readers-"));
  const entry = path.join(root, "entry.mjs");
  const ops = path.join(root, "operations.json");
  writeFileSync(
    entry,
    `const read = () => value;
     ${between}
     const sample = () => value;
     const value = 7;
     export { read, sample };`
  );
  const units = between ? [2, 3] : [1, 2];
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", target: "readers.mjs", units }]));
  return runSplit(entry, ops, path.join(root, "out"), expectedExit, ["--host-promise", "ecmascript"]);
}

test("a deferred reader allows checked exchanges even when the group rotation only proves endings", () => {
  const { out, verdict } = splitReaders("const keys = new WeakSet([]);", 1);
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.guarantee, "up-to-stop");
  assert.deepEqual(verdict.guarantees, [{ operation: 1, coverage: "covered", level: "up-to-stop" }]);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

test("certify both readers without the constructor crossing", async () => {
  const { out, verdict } = splitReaders("", 0);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const { read, sample } = await import(path.join(out, "entry.mjs"));
  assert.deepEqual([read(), sample()], [7, 7]);
});

test("refuse to advance the binding across a call to the retained reader", () => {
  const { entry, out, verdict } = splitReaders("read();", 1);
  assert.equal(observeModule(entry).error, "ReferenceError");
  assert.equal(verdict.refusal.operation, 1);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});
