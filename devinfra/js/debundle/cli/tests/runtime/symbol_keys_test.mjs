import assert from "node:assert/strict";
import { copyFileSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { placement } from "../../check_move.mjs";
import { binding, specArgs, stageSpec } from "./selector_spec.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "symbol_keys");

function split(
  selectors,
  { source = path.join(fixture, "entry.mjs"), owner = "names", host, ownerImports = [], expected = 0 } = {}
) {
  const sourceText = readFileSync(source, "utf8");
  const spec = stageSpec(
    sourceText,
    selectors.map((name) => binding(name)),
    { owner, host, ownerImports }
  );
  const { out } = spec;
  const verdict = placement(specArgs(spec), expected);
  if (expected === 1) {
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  }
  return { out, verdict };
}

function accept(selectors, modules, options = {}) {
  const { out, verdict } = split(selectors, options);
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
  accept(["names"], ["entry.mjs", "main/names.mjs"]);
});

test("the class moves with the constants its computed keys read", () => {
  accept(["names", "prefix", "Catalog"], ["entry.mjs", "main/catalog.mjs"], { owner: "catalog" });
});

test("refuse moving the class ahead of the constants its definition reads", () => {
  split(["Catalog"], { owner: "catalog", ownerImports: [{ chunk: "main" }], expected: 1 });
});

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

  split(["Symbol", "Catalog"], { source: entry, owner: "catalog", host: { builtins: ["ecmascript"] }, expected: 1 });
});
