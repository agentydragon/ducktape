import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";
import { dump } from "../frontend/parser.mjs";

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
  const verdict = JSON.parse(
    execFileSync(process.env.OPERATIONS, ["--placement-only", source, path.join(fixture, "operation.json"), out])
  );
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
  writeFileSync(operation, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units }]));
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

test("keep an initialized numeric operand across a long prefix", () => {
  const padding = Array.from({ length: 40 }, (_, i) => `const pad${i} = ${i};`);
  const source = [
    "const seed = 6;",
    ...padding,
    "const answer = seed * 7;",
    "const code = 1;",
    "export const result = answer + code;",
  ].join("\n");
  const prefix = Array.from({ length: padding.length + 1 }, (_, i) => i);
  assert.equal(checkMove(source, [...prefix, prefix.length + 1], 0).status, "accepted");
});

const exchange = path.join(import.meta.dirname, "fixtures", "initializer_exchange");
const host = path.join(fixture, "host.mjs");

function declarationsInEvaluationOrder(entry) {
  const seen = new Set();
  function visit(file) {
    if (seen.has(file)) return [];
    seen.add(file);
    const body = dump(readFileSync(file, "utf8")).body;
    return [
      ...body
        .filter((stmt) => stmt.type === "ImportDeclaration")
        .flatMap((stmt) => visit(path.resolve(path.dirname(file), stmt.source.value))),
      ...body.flatMap((stmt) => (stmt.declaration ?? stmt).declarations?.map((decl) => decl.id.name) ?? []),
    ];
  }
  return visit(entry);
}

function runExchange(source, log, out, expectedStatus) {
  const run = spawnSync(
    process.env.OPERATIONS,
    ["--placement-only", path.join(exchange, source), path.join(exchange, log), out],
    {
      encoding: "utf8",
    }
  );
  assert.ifError(run.error);
  assert.equal(run.status, expectedStatus, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
}

for (const log of ["operations", "successive"]) {
  test(`check numeric and literal exchanges in the ${log} log`, () => {
    const out = path.join(process.env.TEST_TMPDIR, log);
    const verdict = runExchange("entry.mjs", log + ".json", out, 0);
    assert.equal(verdict.status, "accepted");
    const entry = path.join(out, "entry.mjs");
    assert.deepEqual(declarationsInEvaluationOrder(entry), ["scale", "third", "code", "first", "second", "result"]);
    const consumer = path.join(exchange, "consumer.mjs");
    const original = observeModule(consumer, host);
    assert.deepEqual(original, { output: "[42,5,8,1]\nresult 56\n", exports: { bindings: { result: 56 } } });
    const emittedConsumer = path.join(out, "consumer.mjs");
    copyFileSync(consumer, emittedConsumer);
    assert.deepEqual(observeModule(emittedConsumer, host), original);
  });
}

for (const [name, first, expected] of [
  ["closure", "mockDateTime", true],
  ["capture", "getDateTime", true],
  ["functions", "second", [true, true, true, true, true]],
]) {
  test(`exchange closure creation in ${name} at every fuel`, () => {
    const out = path.join(process.env.TEST_TMPDIR, name);
    const verdict = runExchange(name + ".mjs", name + ".json", out, 0);
    assert.equal(verdict.guarantee, "all-outcomes");
    const emitted = path.join(out, name + ".mjs");
    assert.equal(declarationsInEvaluationOrder(emitted)[0], first);
    const original = observeModule(path.join(exchange, name + ".mjs"), host);
    assert.deepEqual(original.exports.result, expected);
    assert.deepEqual(observeModule(emitted, host), original);
  });
}

for (const [name, refusedPair] of [
  ["eager", /units 0 and 1/],
  ["tdz", /units 0 and 2/],
  ["calls", /units 0 and 1/],
]) {
  test(`refuse the ${name} exchange before publishing files`, () => {
    const out = path.join(process.env.TEST_TMPDIR, name);
    const verdict = runExchange(name + ".mjs", name + ".json", out, 1);
    assert.match(verdict.reason, refusedPair);
    assert.equal(existsSync(out), false);
  });
}

test("move a literal that cannot throw ahead of an initializer that coerces a host value", () => {
  const out = path.join(process.env.TEST_TMPDIR, "coercion");
  assert.equal(runExchange("coercion.mjs", "coercion.json", out, 0).status, "accepted");
  const host = path.join(process.env.TEST_TMPDIR, "operand.mjs");
  writeFileSync(host, "globalThis.operand = () => 6;\n");
  const original = observeModule(path.join(exchange, "coercion.mjs"), host);
  assert.deepEqual(original, { output: "", exports: { result: 43 } });
  assert.deepEqual(observeModule(path.join(out, "coercion.mjs"), host), original);
});

test("refuse to repair a read that throws in the original temporal dead zone", () => {
  const source = "const n = later * 7; const later = 6; export const result = n;";
  assert.match(checkMove(source, [1], 1).reason, /operation 1: .*source order/);
});
