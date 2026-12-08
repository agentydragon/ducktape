import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";
import { dump } from "../frontend/parser.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "computed_keys");
const host = path.join(import.meta.dirname, "fixtures", "computed_initializer", "host.mjs");

function run(args, expectedExit) {
  const result = spawnSync(process.env.OPERATIONS, ["--placement-only", ...args], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return JSON.parse(result.stdout);
}

test("move an object literal with computed primitive keys ahead of a host call", () => {
  const out = path.join(process.env.TEST_TMPDIR, "computed-keys");
  const verdict = run([path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out], 0);
  assert.equal(verdict.status, "accepted");
  const consumer = path.join(fixture, "consumer.mjs");
  const original = observeModule(consumer, host);
  assert.deepEqual(original, {
    output: '["sizes"]\n{"6":"six","s":100,"l":1000,"null":true} 6,s,l,null\n',
    exports: {},
  });
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  assert.deepEqual(observeModule(emittedConsumer, host), original);
});

function checkMove(source, move) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "keys-"));
  const ast = path.join(tmp, "input.json");
  const operation = path.join(tmp, "move.json");
  writeFileSync(ast, JSON.stringify(dump(source)));
  writeFileSync(operation, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", ...move }]));
  return run([ast, operation], 1);
}

test("refuse a computed key that reads a binding before its initialization", () => {
  // The worker runs first and reads `key` before the entry declares it.
  const source =
    '!(function () { globalThis.seen = "prologue"; })(); const key = "k"; const table = { [key]: 1 }; export { table, key };';
  const verdict = checkMove(source, { units: [2] });
  assert.match(verdict.reason, /unit 2 may read a binding before its initialization \(TDZ\)/);
});

for (const kind of ["const", "var"]) {
  test(`refuse a computed key whose ${kind} binding holds an object with toString`, () => {
    const source = `${kind} key = { toString() { return "k"; } }; report(0); const table = { [key]: 1 }; export { table };`;
    const verdict = checkMove(source, { units: [0, 2] });
    assert.match(verdict.reason, /units 1 and 2/);
  });
}
