import assert from "node:assert/strict";
import { copyFileSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { movedLeaf, certify, previewAfterRefusal, refuseFirstOperation, stageMove } from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "computed_initializer");

function importsOf(file) {
  return parseModule(file)
    .body.filter((stmt) => stmt.type === "ImportDeclaration")
    .map((stmt) => [stmt.source.value, stmt.specifiers.map((spec) => spec.local.name)]);
}

test("move scale and its computed consumer into separate modules", () => {
  const source = path.join(fixture, "entry.mjs");
  const host = path.join(fixture, "host.mjs");
  const out = path.join(process.env.TEST_TMPDIR, "computed-split");
  const verdict = previewAfterRefusal([source, path.join(fixture, "operation.json"), out], {
    stop: "report",
    level: "all-outcomes",
  });
  assert.deepEqual(verdict.modules.toSorted(), ["base.mjs", "calc.mjs", "entry.mjs"]);
  const entry = path.join(out, "entry.mjs");
  assert.deepEqual(importsOf(entry), [["./calc.mjs", ["answer"]]]);
  assert.deepEqual(importsOf(path.join(out, "calc.mjs")), [["./base.mjs", ["scale"]]]);
  const original = observeModule(source, host);
  assert.deepEqual(original, { output: "[42]\n", exports: { result: 42 } });
  assert.deepEqual(observeModule(entry, host), original);
});

function checkResult(source, units, result) {
  const { entry, operation, out } = stageMove(source, units, movedLeaf);
  certify(entry, operation, out);
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: { result } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
}

test("accept unary, logical and conditional initializers without a retained expression", () => {
  const source =
    'const n = -1; const enabled = n < 0 && !!n; const label = enabled ? "on" : "off"; export const result = label;';
  checkResult(source, [0, 1, 2], "on");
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
  checkResult(source, [...prefix, prefix.length + 1], 43);
});

const exchange = path.join(import.meta.dirname, "../../fixtures", "initializer_exchange");
const host = path.join(fixture, "host.mjs");

function declarationsInEvaluationOrder(entry) {
  const seen = new Set();
  function visit(file) {
    if (seen.has(file)) return [];
    seen.add(file);
    const body = parseModule(file).body;
    return [
      ...body
        .filter((stmt) => stmt.type === "ImportDeclaration")
        .flatMap((stmt) => visit(path.resolve(path.dirname(file), stmt.source.value))),
      ...body.flatMap((stmt) => (stmt.declaration ?? stmt).declarations?.map((decl) => decl.id.name) ?? []),
    ];
  }
  return visit(entry);
}

for (const log of ["operations", "successive"]) {
  test(`check numeric and literal exchanges in the ${log} log`, () => {
    const out = path.join(process.env.TEST_TMPDIR, log);
    previewAfterRefusal([path.join(exchange, "entry.mjs"), path.join(exchange, log + ".json"), out], {
      stop: "report",
      level: "all-outcomes",
    });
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
    certify(path.join(exchange, name + ".mjs"), path.join(exchange, name + ".json"), out);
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
    const source = path.join(exchange, name + ".mjs");
    const verdict = refuseFirstOperation([source, path.join(exchange, name + ".json"), out]);
    assert.match(verdict.reason, refusedPair);
    // Force the requested order without going through the publisher.
    const text = readFileSync(source, "utf8");
    const moved = parseModule(source).body[name === "tdz" ? 2 : 1];
    const early = out + ".mjs";
    writeFileSync(
      early,
      text.slice(moved.start, moved.end) + "\n" + text.slice(0, moved.start) + text.slice(moved.end)
    );
    const before = observeModule(source, host);
    const after = observeModule(early, host);
    if (name === "calls") {
      assert.equal(before.output, "[1]\n[2]\n");
      assert.equal(after.output, "[2]\n[1]\n");
    } else if (name === "eager") {
      assert.equal(before.exports.result, false);
      assert.equal(after.exports.result, true);
    } else {
      assert.equal(before.exports.result, 48);
      assert.equal(after.error, "ReferenceError");
    }
  });
}

test("move a literal that cannot throw ahead of an initializer that coerces a host value", () => {
  const out = path.join(process.env.TEST_TMPDIR, "coercion");
  previewAfterRefusal([path.join(exchange, "coercion.mjs"), path.join(exchange, "coercion.json"), out], {
    stop: "operand",
    level: "up-to-stop",
  });
  const host = path.join(process.env.TEST_TMPDIR, "operand.mjs");
  writeFileSync(host, "globalThis.operand = () => 6;\n");
  const original = observeModule(path.join(exchange, "coercion.mjs"), host);
  assert.deepEqual(original, { output: "", exports: { result: 43 } });
  assert.deepEqual(observeModule(path.join(out, "coercion.mjs"), host), original);
});

test("refuse to repair a read that throws in the original temporal dead zone", () => {
  const source = "const n = later * 7; const later = 6; export const result = n;";
  const { entry, operation, out } = stageMove(source, [1], movedLeaf);
  assert.match(refuseFirstOperation([entry, operation, out]).reason, /cannot exchange units 0 and 1/);
  assert.equal(observeModule(entry).error, "ReferenceError");
  const repaired = out + ".mjs";
  writeFileSync(repaired, "const later = 6; const n = later * 7; export const result = n;");
  assert.equal(observeModule(repaired).exports.result, 42);
});
