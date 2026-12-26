import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { standardBuiltins } from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "tagged_templates");
const operations = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));

function split(input, log, flags = []) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "tagged-templates-"));
  const moves = path.join(root, "operations.json");
  writeFileSync(moves, JSON.stringify(log));
  const out = path.join(root, "out");
  const run = spawnSync(process.env.DEBUNDLE, [...flags, path.join(fixture, input), moves, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  return { out, modules: verdict.modules.toSorted() };
}

// The checked graph runs each tag and mutates the Set during startup.
// Node reports on the actual template objects returned by that graph.
const observer = path.join(fixture, "observe.mjs");
const original = observeModule(observer);

function observe(out) {
  const file = path.join(out, "observe.mjs");
  copyFileSync(observer, file);
  return observeModule(file);
}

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
  assert.deepEqual(observe(out), original);
});

test("a graph input moves a unit beside its tagged templates", async () => {
  const { out, modules } = split(
    "consumer.mjs",
    [{ ...operations[2], importOrder: [], imports: { "entry.mjs": ["bar.mjs"], "consumer.mjs": ["entry.mjs"] } }],
    standardBuiltins
  );
  assert.deepEqual(modules, ["bar.mjs", "consumer.mjs", "entry.mjs"]);
  for (const root of [fixture, out]) {
    const consumer = await import(pathToFileURL(path.join(root, "consumer.mjs")));
    assert.deepEqual(Object.keys(consumer), ["a", "b", "bar", "c", "count", "d", "repeated", "result"]);
  }
  assert.deepEqual(observe(out), original);
});
