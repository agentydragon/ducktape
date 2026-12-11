import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "tagged_templates");
const operations = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));

function split(input, log, flags = []) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "tagged-templates-"));
  const moves = path.join(root, "operations.json");
  writeFileSync(moves, JSON.stringify(log));
  const out = path.join(root, "out");
  const run = spawnSync(process.env.OPERATIONS, [...flags, path.join(fixture, input), moves, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  return { out, modules: verdict.modules.toSorted(), ordered: verdict.orderedLinkedReadback };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("each site has one frozen template object with its raw strings", () => {
  assert.deepEqual(original, {
    output:
      "true false 2\n" +
      '[["a","A"],["a","\\\\x41"],["a","A"],["a","\\\\x41"]]\n' +
      "true true 0,1\n" +
      'true [[null,""],["\\\\unicode\\\\x",""]] true\n' +
      "b 7\n",
    exports: {},
  });
});

test("moved sites keep their template object identity, strings and member receivers", () => {
  const { out, modules } = split("entry.mjs", operations);
  assert.deepEqual(modules, ["bar.mjs", "entry.mjs", "one.mjs", "rest.mjs"]);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("a graph input moves a unit beside its tagged templates", () => {
  const { out, modules, ordered } = split("consumer.mjs", operations.slice(2), ["--placement-only"]);
  assert.equal(ordered, true);
  assert.deepEqual(modules, ["bar.mjs", "consumer.mjs", "entry.mjs"]);
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});
