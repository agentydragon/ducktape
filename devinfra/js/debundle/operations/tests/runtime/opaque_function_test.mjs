import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "opaque_function");

function move(source, operations, out, expectedExit) {
  const run = spawnSync(process.env.OPERATIONS, ["--placement-only", source, operations, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
}

function split(operations, expectedExit) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "opaque-function-"));
  const log = path.join(root, "operations.json");
  writeFileSync(log, JSON.stringify(operations));
  const out = path.join(root, "out");
  return { out, verdict: move(path.join(fixture, "entry.mjs"), log, out, expectedExit) };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));
const operations = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));

test("the opaque function fixture observes hoisted calls, async and generator functions", () => {
  assert.deepEqual(original, {
    output: "9 early:3\n21 1,4,7 late:7 2\nAsyncFunction GeneratorFunction\n13 scaled,1,steps,1\n",
    exports: {},
  });
});

test("move functions with opaque bodies that the entry calls before their declarations", () => {
  const { out, verdict } = split(operations, 0);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "functions.mjs", "values.mjs"]);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

function rejectUnits(units, reason) {
  const { out, verdict } = split(
    [
      {
        source: "entry.mjs",
        target: "worker.mjs",
        units,
        importOrder: ["entry.mjs"],
        imports: { "entry.mjs": ["worker.mjs"] },
      },
    ],
    1
  );
  assert.match(verdict.reason, reason);
  assert.equal(existsSync(out), false);
}

test("refuse to move an opaque function away from a binding it writes", () => {
  rejectUnits([7], /assignment to imported binding calls/);
});

test("refuse an opaque function whose capture would resolve through a new entry export", () => {
  // `total` reads `scale`, which would stay in the entry and become a cyclic import.
  rejectUnits([4], /entry exports (?:do not resolve|resolve to different linked cells)/);
});
