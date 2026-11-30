import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../TestSupport/observe_module.mjs";
import { dump } from "../../translation/parser.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "computed_initializer");

function importsOf(file) {
  return dump(readFileSync(file, "utf8"))
    .body.filter((stmt) => stmt.type === "ImportDeclaration")
    .map((stmt) => [stmt.source.value, stmt.specifiers.map((spec) => spec.local.name)]);
}

test("move scale and its computed consumer into successive workers", () => {
  const source = path.join(fixture, "entry.mjs");
  const host = path.join(fixture, "host.mjs");
  const out = path.join(process.env.TEST_TMPDIR, "computed-split");
  const verdict = JSON.parse(execFileSync(process.env.OPERATIONS, [source, path.join(fixture, "operation.json"), out]));
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.modules.toSorted(), ["base.mjs", "calc.mjs", "entry.mjs"]);
  const entry = path.join(out, "entry.mjs");
  assert.deepEqual(importsOf(entry), [["./calc.mjs", ["answer"]]]);
  assert.deepEqual(importsOf(path.join(out, "calc.mjs")), [["./base.mjs", ["scale"]]]);
  const original = observeModule(source, host);
  assert.deepEqual(original, { output: "[42]\n", exports: { result: 42 } });
  assert.deepEqual(observeModule(entry, host), original);
});

function checkMove(source, units, expectedExit) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "initializer-"));
  const ast = path.join(tmp, "input.json");
  const operation = path.join(tmp, "move.json");
  writeFileSync(ast, JSON.stringify(dump(source)));
  writeFileSync(operation, JSON.stringify({ source: "entry.mjs", target: "worker.mjs", units }));
  const run = spawnSync(process.env.OPERATIONS, [ast, operation], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
}

test("accept unary, logical and conditional initializers without a retained expression", () => {
  const source =
    'const n = -1; const enabled = n < 0 && !!n; const label = enabled ? "on" : "off"; export const result = label;';
  assert.equal(checkMove(source, [0, 1, 2], 0).status, "accepted");
});

test("extract a literal across an independent arithmetic initializer", () => {
  const exchange = path.join(import.meta.dirname, "fixtures", "initializer_exchange");
  const source = path.join(exchange, "entry.mjs");
  const host = path.join(fixture, "host.mjs");
  const out = path.join(process.env.TEST_TMPDIR, "initializer-exchange");
  const verdict = JSON.parse(
    execFileSync(process.env.OPERATIONS, [source, path.join(exchange, "operations.json"), out])
  );
  assert.deepEqual(verdict.modules.toSorted(), ["code.mjs", "entry.mjs", "scale.mjs"]);
  const entry = path.join(out, "entry.mjs");
  assert.deepEqual(importsOf(entry), [
    ["./scale.mjs", ["scale"]],
    ["./code.mjs", ["code"]],
  ]);
  const original = observeModule(source, host);
  assert.deepEqual(original, { output: "[42,1]\n", exports: { result: 43 } });
  assert.deepEqual(observeModule(entry, host), original);
});

test("refuse to move an initializer before the const it reads", () => {
  const source = "const n = later * 7; const later = 6; export const result = n;";
  assert.match(checkMove(source, [1], 1).reason, /operation 1: .*source order/);
});

test("refuse to exchange independent host calls", () => {
  const source = "const first = make(1); const second = make(2); export const result = first + second;";
  assert.match(checkMove(source, [1], 1).reason, /operation 1: .*source order/);
});
