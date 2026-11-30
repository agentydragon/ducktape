import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";
import { dump } from "../../translation/parser.mjs";

function move(name, expectedExit) {
  const fixture = path.join(import.meta.dirname, "fixtures", name);
  const source = path.join(fixture, "entry.mjs");
  const out = path.join(process.env.TEST_TMPDIR, name);
  const run = spawnSync(process.env.OPERATIONS, [source, path.join(fixture, "operation.json"), out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return { source, out, verdict: JSON.parse(run.stdout) };
}

test("extract constants while the entry still prints count once and exports its value", () => {
  const { source, out, verdict } = move("retained_log", 0);
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "worker.mjs"]);
  const entry = path.join(out, "entry.mjs");
  const imports = dump(readFileSync(entry, "utf8")).body.filter((s) => s.type === "ImportDeclaration");
  assert.deepEqual(
    imports.map((s) => s.source.value),
    ["./worker.mjs"]
  );
  assert.deepEqual(imports[0].specifiers.map((s) => s.local.name).toSorted(), ["count", "peer"]);
  const original = observeModule(source);
  assert.deepEqual(original, { output: "count 7\n", exports: { result: 7 } });
  assert.deepEqual(observeModule(entry), original);
});

test("refuse to move a throwing initializer ahead of the retained log", () => {
  const { source, out, verdict } = move("hoisted_throw", 1);
  assert.deepEqual(observeModule(source), { output: "before initializer 7\n", error: "ReferenceError" });
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /order|schedule/i);
  assert.equal(existsSync(out), false);
});
