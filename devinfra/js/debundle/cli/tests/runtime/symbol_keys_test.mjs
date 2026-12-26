import assert from "node:assert/strict";
import { copyFileSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../test_support/observe_module.mjs";
import { placement, standardBuiltins } from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "symbol_keys");

function split(operations, { entry = path.join(fixture, "entry.mjs"), flags = [], expected = 0 } = {}) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "symbol-keys-"));
  const log = path.join(root, "operations.json");
  writeFileSync(log, JSON.stringify(operations));
  const out = path.join(root, "out");
  const verdict = placement([...flags, entry, log, out], expected);
  if (expected === 1) {
    assert.equal(verdict.refusal.operation, 1);
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  }
  return { out, verdict };
}

function accept(operations, modules) {
  const { out, verdict } = split(operations);
  assert.deepEqual(verdict.modules.toSorted(), modules);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
}

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("the symbol-keys fixture iterates, counts and tags the class", () => {
  assert.deepEqual(original, {
    output: "alpha\nbeta\nalpha,beta 2 2 items\n[object Catalog] 0 2\n",
    exports: {},
  });
});

test("a class with symbol and computed keys stays behind while the units around it move", () => {
  accept(JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8")), ["entry.mjs", "names.mjs"]);
});

test("the class moves with the constants its computed keys read", () => {
  accept(
    [
      {
        source: "entry.mjs",
        target: "catalog.mjs",
        units: [0, 1, 2],
        importOrder: [],
        imports: { "entry.mjs": ["catalog.mjs"] },
      },
    ],
    ["catalog.mjs", "entry.mjs"]
  );
});

test("refuse moving the class ahead of the constants its definition reads", () => {
  split(
    [
      {
        source: "entry.mjs",
        target: "catalog.mjs",
        units: [2],
        importOrder: ["entry.mjs"],
        imports: { "entry.mjs": ["catalog.mjs"] },
      },
    ],
    { expected: 1 }
  );
});

const standard = standardBuiltins;

test("a shadowed Symbol getter still runs where the class is initialized", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "shadowed-symbol-"));
  const entry = path.join(root, "entry.mjs");
  const shadow = 'const Symbol = { get iterator() { console.log("key"); return "each"; } };';
  const log = 'console.log("before");';
  const cls = "class Catalog { [Symbol.iterator]() {} }";
  writeFileSync(entry, [shadow, log, cls].join("\n"));
  const reordered = path.join(root, "reordered.mjs");
  writeFileSync(reordered, [shadow, cls, log].join("\n"));
  assert.deepEqual(observeModule(entry), { output: "before\nkey\n", exports: {} });
  assert.deepEqual(observeModule(reordered), { output: "key\nbefore\n", exports: {} });

  split(
    [
      {
        source: "entry.mjs",
        target: "catalog.mjs",
        units: [0, 2],
        importOrder: [],
        imports: { "entry.mjs": ["catalog.mjs"] },
      },
    ],
    { entry, flags: standard, expected: 1 }
  );
});
