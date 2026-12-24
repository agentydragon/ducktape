import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const workerLeaf = { target: "worker.mjs", importOrder: [], imports: { "entry.mjs": ["worker.mjs"] } };

const fixture = path.join(import.meta.dirname, "../../fixtures", "effect_exchange");

function move(source, operations, out, expectedExit) {
  const run = spawnSync(process.env.DEBUNDLE, ["--placement-only", source, operations, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
}

const original = observeModule(path.join(fixture, "consumer.mjs"));
const operations = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));

test("the fixture observes the prologue's global write, values and identities", () => {
  assert.deepEqual(original, {
    output:
      '{"prologue":"registered"}\n' +
      '[{"id":"first","items":["a","b"]},{"id":"second","items":["c"]}] first:2 second:1\n' +
      "true true true\n" +
      "6 true true\n",
    exports: {},
  });
});

for (const count of [1, 2, 3]) {
  const moved = operations.slice(0, count);
  test(`move ${moved.map((op) => op.target).join(", ")} ahead of the effectful prologue`, () => {
    const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "effect-exchange-"));
    const log = path.join(root, "operations.json");
    writeFileSync(log, JSON.stringify(moved));
    const out = path.join(root, "out");
    const verdict = move(path.join(fixture, "entry.mjs"), log, out, 0);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", ...moved.map((op) => op.target)].toSorted());
    assert.deepEqual(
      verdict.guarantees.map((g) => g.level),
      moved.map(() => "up-to-stop")
    );
    copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
    assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
  });
}

const indexFixture = path.join(import.meta.dirname, "../../fixtures", "index_exchange");
const indexOriginal = observeModule(path.join(indexFixture, "consumer.mjs"));

test("the index fixture observes the prologue, the aliased tables and a mutation", () => {
  assert.deepEqual(indexOriginal, {
    output: '{"prologue":"registered"}\n' + "true true 2\n" + "3 wave smile tree\n",
    exports: {},
  });
});

test("move an index object over two moved tables ahead of the effectful prologue", () => {
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "index-exchange-")), "out");
  const verdict = move(path.join(indexFixture, "entry.mjs"), path.join(indexFixture, "operations.json"), out, 0);
  assert.deepEqual(verdict.modules.toSorted(), ["categories.mjs", "emojis.mjs", "entry.mjs", "index.mjs"]);
  copyFileSync(path.join(indexFixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), indexOriginal);
});

const observersFixture = path.join(import.meta.dirname, "../../fixtures", "unreachable_observers");
const observersOriginal = observeModule(path.join(observersFixture, "consumer.mjs"));

test("the observer fixture reads the moved declarations through a later module's hoisted functions", () => {
  assert.deepEqual(observersOriginal, {
    output: '{"prologue":"registered"}\n' + "default/library:2:2 library search true\n" + "default/library:3 default\n",
    exports: {},
  });
});

test("move declarations ahead of the prologue that only unreachable hoisted functions observe", () => {
  // `describe` and `count` in `later.mjs` capture each other and read `items`
  // and `sidebar`. No unit that runs before the moved declarations reaches them.
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "unreachable-observers-")), "out");
  const verdict = move(
    path.join(observersFixture, "entry.mjs"),
    path.join(observersFixture, "operations.json"),
    out,
    0
  );
  assert.ok(verdict.modules.includes("sidebar.mjs"), JSON.stringify(verdict.modules));
  copyFileSync(path.join(observersFixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), observersOriginal);
});

function rejectMove(input, units, reason, layout, extraFiles = {}) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "effect-refusal-"));
  const source = path.join(root, "entry.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(source, input);
  for (const [file, contents] of Object.entries(extraFiles)) writeFileSync(path.join(root, file), contents);
  writeFileSync(log, JSON.stringify([{ source: "entry.mjs", units, ...layout }]));
  const verdict = move(source, log, out, 1);
  assert.match(verdict.reason, reason);
  assert.equal(existsSync(out), false);
  return verdict;
}

test("refuse an initializer that reads a cell an earlier effect writes", () => {
  // The source table holds 2; the moved one would hold 1. The hoisted `bump`
  // that the crossed call runs captures `shared`.
  const verdict = rejectMove(
    "let shared = 1; function bump() { shared = 2; } bump(); const table = [shared]; export { table };",
    [0, 1, 3],
    /cannot exchange units 2 and 3: .*; unit 1 may let crossed code write the binding of unit 0 that unit 3 reads/,
    workerLeaf
  );
  const { cause, subject, pivotUnit, unit } = verdict.refusal.scheduleFailure.regionWitness;
  assert.equal(pivotUnit, 3);
  assert.equal(unit, 0);
  assert.deepEqual(subject, {
    kind: "read-binding",
    binding: { name: "shared", address: { unit: 0, region: 1, index: 0 } },
  });
  assert.equal(cause.kind, "window-scope");
  assert.equal(cause.position, "already-evaluated");
  assert.equal(cause.unit, 1);
  assert.deepEqual(cause.access.capture, { kind: "binding", binding: subject.binding });
});

test("refuse an initializer whose crossed unit writes the binding it reads", () => {
  // The source index holds 2; the moved one would read `undefined` from the
  // entry, which links `shared` before the worker runs.
  const verdict = rejectMove(
    "var shared = 1; shared = 2; const index = { shared: shared }; export { index, shared };",
    [2],
    /crossed unit 0 may write the binding of unit 0 that unit 2 reads/,
    { target: "worker.mjs", importOrder: ["entry.mjs"], imports: { "entry.mjs": ["worker.mjs"] } }
  );
  const { cause } = verdict.refusal.scheduleFailure.regionWitness;
  assert.deepEqual(cause, {
    kind: "window-scope",
    position: "would-be-crossed",
    unit: 0,
    access: { kind: "runs-in-region" },
  });
});

test("refuse an initializer that reads a binding in its TDZ", () => {
  // The worker runs first and reads `table` before the entry declares it.
  rejectMove(
    '!(function () { globalThis.seen = "prologue"; })(); const table = [1]; const index = { table: table }; export { index, table };',
    [2],
    /unit 2 may read a binding before its initialization \(TDZ\)/,
    { target: "worker.mjs", importOrder: ["entry.mjs"], imports: { "entry.mjs": ["worker.mjs"] } }
  );
});

test("refuse to initialize a binding that an earlier effect reads in its TDZ", () => {
  const verdict = rejectMove(
    '!(function () { try { console.log(table.length); } catch (error) { console.log("before table"); } })(); const table = [1, 2]; export { table };',
    [1],
    /unit 0 has access to the moved region of unit 1; unit 1 would move ahead of unit 0/,
    workerLeaf
  );
  const { accessingUnit, cause, subject } = verdict.refusal.scheduleFailure.regionWitness;
  assert.equal(accessingUnit, 0);
  assert.equal(cause.position, "would-be-crossed");
  const binding = { name: "table", address: { unit: 1, region: 2, index: 0 } };
  assert.deepEqual(subject, { kind: "moved-allocation", bindings: [binding] });
  assert.deepEqual(cause.access, {
    kind: "capture",
    node: { kind: "binding", address: binding.address },
    capture: { kind: "binding", binding },
  });
});

test("refuse to initialize a binding captured by an earlier opaque effect", () => {
  // The host may call the callback before the table exists.
  rejectMove(
    "register(() => table.length); const table = [1, 2]; export { table };",
    [1],
    /unit 0 has access to the moved region of unit 1/,
    workerLeaf
  );
});

test("refuse to initialize a binding a hoisted function reads before it runs", () => {
  rejectMove(
    "function peek() { return table.length; } console.log(peek()); const table = [1, 2]; export { table };",
    [2],
    /the linked state already exposes the region of unit 2: the moved window reaches /,
    workerLeaf
  );
});

test("refuse to initialize a binding whose hoisted observers a crossed unit hands to the host", () => {
  // The host may call `peek` before `table` exists; `peek` and `echo` capture each other.
  const verdict = rejectMove(
    'import "./empty.mjs"; globalThis.hook = peek; const table = [1, 2]; function peek() { return table.length + echo(); } function echo() { return peek.length; } export { table };',
    [2],
    /the linked state already exposes the region of unit 2: the moved window reaches/,
    { target: "worker.mjs", importOrder: [], imports: { "entry.mjs": ["empty.mjs", "worker.mjs"] } },
    { "empty.mjs": "" }
  );
  const { cause } = verdict.refusal.scheduleFailure.regionWitness;
  assert.equal(cause.kind, "linked-state");
  const peek = { name: "peek", address: { unit: 3, region: 4, index: 0 } };
  const table = { name: "table", address: { unit: 2, region: 3, index: 0 } };
  assert.deepEqual(cause.path, {
    root: {
      kind: "unit-capture",
      unit: 1,
      position: "would-be-crossed",
      node: { kind: "binding", address: peek.address },
      capture: { kind: "binding", binding: peek },
    },
    steps: [
      { kind: "record", node: { kind: "object", address: peek.address } },
      {
        kind: "closure-capture",
        node: { kind: "binding", address: table.address },
        capture: { kind: "binding", binding: table },
      },
    ],
  });
});

test("report the direct schedule obligation and the units it would move across", () => {
  const code =
    'import "./empty.mjs"; function peek() { return table; } console.log(peek()); const table = 2; export { table };';
  const verdict = rejectMove(
    code,
    [3],
    /the linked state already exposes the region of unit 3/,
    { target: "worker.mjs", importOrder: ["entry.mjs"], imports: { "entry.mjs": ["empty.mjs", "worker.mjs"] } },
    { "empty.mjs": "" }
  );
  assert.equal(verdict.refusal.primaryCause, "direct");
  const { obligation, namedUnits, movedUnits, crossedUnits, regionWitness } = verdict.refusal.scheduleFailure;
  assert.match(obligation, /the linked state already exposes the region of unit 3/);
  assert.ok(namedUnits.length > 0, JSON.stringify(verdict.refusal.scheduleFailure));
  assert.ok(movedUnits.length > 0, JSON.stringify(verdict.refusal.scheduleFailure));
  assert.ok(crossedUnits.length > 0, JSON.stringify(verdict.refusal.scheduleFailure));
  const pivot = namedUnits.find(({ id }) => id === regionWitness.pivotUnit);
  assert.equal(code.slice(...pivot.source.range), "table = 2");
  assert.equal(regionWitness.unit, 3);
  assert.equal(regionWitness.region, 4);
  assert.equal(regionWitness.pivotUnit, 3);
  assert.equal(regionWitness.cause.kind, "linked-state");
  const { path } = regionWitness.cause;
  const table = { name: "table", address: { unit: 3, region: 4, index: 0 } };
  assert.deepEqual(path, {
    root: {
      kind: "unit-capture",
      unit: 1,
      position: "would-be-crossed",
      node: { kind: "binding", address: table.address },
      capture: { kind: "binding", binding: table },
    },
    steps: [],
  });
  assert.deepEqual(regionWitness.subject.bindings, [table]);
  assert.ok(movedUnits.every(({ source, candidate }) => source.position > candidate.position));
  assert.ok(crossedUnits.every(({ source, candidate }) => source.position < candidate.position));
  for (const { source, candidate } of namedUnits) {
    assert.equal(Number.isInteger(source.position), true);
    assert.equal(Number.isInteger(candidate.position), true);
  }
});

test("a static field can read its initialized class binding ahead of the prologue", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "class-self-"));
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    entry,
    '!(function () { globalThis.seen = "prologue"; })(); class Box { static self = Box; } export { Box };'
  );
  writeFileSync(log, JSON.stringify([{ source: "entry.mjs", units: [1], ...workerLeaf }]));
  const verdict = move(entry, log, out, 0);
  assert.equal(verdict.guarantee, "up-to-stop");
  for (const dir of [root, out]) {
    const consumer = path.join(dir, "consumer.mjs");
    writeFileSync(
      consumer,
      'import { Box } from "./entry.mjs"; console.log(globalThis.seen); export const same = Box.self === Box;'
    );
    assert.deepEqual(observeModule(consumer), { output: "prologue\n", exports: { same: true } });
  }
});

test("a static field cannot run before the external binding it reads", () => {
  rejectMove(
    "const flag = true; class Box { static enabled = flag; } export { Box, flag };",
    [1],
    /before its initialization \(TDZ\)/,
    { ...workerLeaf, importOrder: ["entry.mjs"] }
  );
});

test("a negated local binding runs ahead, but a negated host read does not", () => {
  const program = (value) =>
    `!(function () { globalThis.seen = "prologue"; })(); const flag = ${value}; const record = { negated: !flag }; export { flag, record };`;
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "negated-"));
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(entry, program("1"));
  writeFileSync(log, JSON.stringify([{ source: "entry.mjs", units: [1, 2], ...workerLeaf }]));
  assert.equal(move(entry, log, out, 0).guarantee, "up-to-stop");
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
  rejectMove(program("globalThis.seen"), [1, 2], /cannot exchange units/, workerLeaf);
});

test("the last definition wins when a duplicate key holds a fresh array", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "duplicate-key-"));
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    entry,
    '!(function () { globalThis.seen = "prologue"; })(); const record = { key: 1, key: [2] }; export { record };'
  );
  writeFileSync(log, JSON.stringify([{ source: "entry.mjs", units: [1], ...workerLeaf }]));
  const verdict = move(entry, log, out, 0);
  assert.equal(verdict.guarantee, "up-to-stop");
  for (const dir of [root, out]) {
    const consumer = path.join(dir, "consumer.mjs");
    writeFileSync(consumer, 'import { record } from "./entry.mjs"; console.log(globalThis.seen); export { record };');
    assert.deepEqual(observeModule(consumer), { output: "prologue\n", exports: { record: { key: [2] } } });
  }
});

test("refuse an object literal key with an isolated surrogate before the move check", () => {
  // Decoding already refuses it; the completion fragment excludes it as well.
  rejectMove(
    '!(function () { globalThis.seen = "prologue"; })(); const record = { "\\uD800": 1 }; export { record };',
    [1],
    /string literal differs from its annotation/,
    workerLeaf
  );
});

test("refuse a move that would change which uncaught exception escapes", () => {
  // The original throws naming `first`; running `second` first would throw
  // naming `second`. The guarantee relates uncaught exceptions, so it stays.
  rejectMove(
    "const first = first; const second = second; export const result = second;",
    [1],
    /may not complete ahead of crossed units/,
    workerLeaf
  );
});

function hoistedReaders(effect) {
  return [
    "function read() { return dispatch(); }",
    effect,
    "const table = { value: 12 };",
    "function dispatch() { return lookup(); }",
    'function lookup() { return table["value"]; }',
    "console.log(read());",
  ].join("\n");
}

test("move a table across the inert steps of hoists that capture it transitively", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "hoisted-table-"));
  const source = path.join(root, "entry.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(source, hoistedReaders('console.log("begin");'));
  writeFileSync(
    log,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "table.mjs",
        units: [0, 2, 3, 4],
        importOrder: [],
        imports: { "entry.mjs": ["table.mjs"] },
      },
    ])
  );
  const verdict = move(source, log, out, 0);
  assert.equal(verdict.guarantee, "up-to-stop");
  const observed = observeModule(source);
  assert.deepEqual(observed, { output: "begin\n12\n", exports: {} });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observed);
});

for (const [label, effect] of [
  ["called", "read();"],
  ["handed to the host", "register(read);"],
  ["stored on a host object", "globalThis.exposed = read;"],
]) {
  test(`refuse the table move when its transitive reader is ${label}`, () => {
    rejectMove(hoistedReaders(effect), [0, 2, 3, 4], /region/, workerLeaf);
  });
}
