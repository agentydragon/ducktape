import assert from "node:assert/strict";
import { copyFileSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { outputModule, runSelectorSpec } from "./yaml_spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "computed_initializer");

function importsOf(file) {
  return parseModule(file)
    .body.filter((stmt) => stmt.type === "ImportDeclaration")
    .map((stmt) => [stmt.source.value, stmt.specifiers.map((spec) => spec.local.name)]);
}

test("move scale and its computed consumer into separate modules", () => {
  const source = readFileSync(path.join(fixture, "entry.mjs"), "utf8");
  const options = {
    source,
    host: { builtins: ["ecmascript"] },
    owners: [
      { name: "base", bindings: ["scale"] },
      { name: "calc", bindings: ["answer"], imports: ["base"] },
    ],
    entryImports: ["calc"],
  };
  const strict = runSelectorSpec({ ...options, expectedExit: 1 });
  assert.equal(strict.verdict.reference.end, "stopped");
  const { entry, out, verdict } = runSelectorSpec({ ...options, mode: "placement_only" });
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/base.mjs", "main/calc.mjs"]);
  assert.deepEqual(importsOf(path.join(out, "entry.mjs")), [["./main/calc.mjs", ["answer"]]]);
  assert.deepEqual(importsOf(outputModule(out, "calc")), [["./base.mjs", ["scale"]]]);
  const host = path.join(fixture, "host.mjs");
  const original = observeModule(path.join(fixture, "entry.mjs"), host);
  assert.deepEqual(original, { output: "[42]\n", exports: { result: 42 } });
  assert.deepEqual(observeModule(entry, host), original);
});

function checkResult(source, bindings, result) {
  const { entry, out, verdict } = runSelectorSpec({ source, owners: [{ name: "moved", bindings }] });
  assert.equal(verdict.guarantee, "all_outcomes");
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: { result } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
}

test("accept unary, logical and conditional initializers without a retained expression", () => {
  const source =
    'const n = -1; const enabled = n < 0 && !!n; const label = enabled ? "on" : "off"; export const result = label;';
  checkResult(source, ["n", "enabled", "label"], "on");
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
  checkResult(source, ["seed", ...padding.map((_, i) => `pad${i}`), "code"], 43);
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

test("a selector layout exchanges numeric and literal initializers", () => {
  const source = readFileSync(path.join(exchange, "entry.mjs"), "utf8");
  const options = {
    source,
    host: { builtins: ["ecmascript"] },
    owners: [{ name: "early", bindings: ["scale", "third", "code"] }],
  };
  const strict = runSelectorSpec({ ...options, expectedExit: 1 });
  assert.equal(strict.verdict.reference.end, "stopped");
  const { entry, out } = runSelectorSpec({ ...options, mode: "placement_only" });
  const emitted = path.join(out, "entry.mjs");
  assert.deepEqual(declarationsInEvaluationOrder(emitted), ["scale", "third", "code", "first", "second", "result"]);
  const consumer = path.join(exchange, "consumer.mjs");
  const original = observeModule(consumer, host);
  assert.deepEqual(original, { output: "[42,5,8,1]\nresult 56\n", exports: { bindings: { result: 56 } } });
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  assert.deepEqual(observeModule(emittedConsumer, host), original);
  assert.equal(path.basename(entry), "entry.mjs");
});

for (const [name, first, expected, bindings, imports = []] of [
  ["closure", "mockDateTime", true, ["mockDateTime"]],
  ["capture", "getDateTime", true, ["getDateTime"], [{ chunk: "main" }]],
  ["functions", "second", [true, true, true, true, true], ["second"]],
]) {
  test(`exchange closure creation in ${name}`, () => {
    const source = readFileSync(path.join(exchange, name + ".mjs"), "utf8");
    const owner = name === "functions" ? "second" : name === "capture" ? "reader" : "clock";
    const { entry, out, verdict } = runSelectorSpec({ source, owners: [{ name: owner, bindings, imports }] });
    assert.equal(verdict.guarantee, "all_outcomes");
    const emitted = path.join(out, "entry.mjs");
    assert.equal(declarationsInEvaluationOrder(emitted)[0], first);
    const original = observeModule(path.join(exchange, name + ".mjs"), host);
    assert.deepEqual(original.exports.result, expected);
    assert.deepEqual(observeModule(entry, host), original);
    assert.deepEqual(observeModule(emitted, host), original);
  });
}

for (const [name, binding, reordered] of [
  [
    "eager",
    "mockDateTime",
    "var mockDateTime = null;\nvar initialTime = (() => mockDateTime)();\nexport const result = initialTime === null;",
  ],
  [
    "tdz",
    "answer",
    "const answer = seed * 7;\nconst seed = 6;\nconst independent = 2 * 3;\nexport const result = answer + independent;",
  ],
  [
    "calls",
    "second",
    "/* global report */\nconst second = report(2);\nconst first = report(1);\nexport const result = first + second;",
  ],
]) {
  test(`refuse the ${name} exchange before publishing files`, () => {
    const source = readFileSync(path.join(exchange, name + ".mjs"), "utf8");
    const { entry, verdict } = runSelectorSpec({
      source,
      owners: [{ name: "moved", bindings: [binding] }],
      expectedExit: 1,
    });
    assert.equal(verdict.status, "rejected");
    const early = path.join(process.env.TEST_TMPDIR, name + "-reordered.mjs");
    writeFileSync(early, reordered);
    const before = observeModule(entry, host);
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

test("refuse to repair a read that throws in the original temporal dead zone", () => {
  const source = "const n = later * 7; const later = 6; export const result = n;";
  const { entry, verdict } = runSelectorSpec({
    source,
    owners: [{ name: "moved", bindings: ["later"] }],
    expectedExit: 1,
  });
  assert.equal(verdict.status, "rejected");
  assert.equal(observeModule(entry).error, "ReferenceError");
  const repaired = path.join(process.env.TEST_TMPDIR, "computed-repaired.mjs");
  writeFileSync(repaired, "const later = 6; const n = later * 7; export const result = n;");
  assert.equal(observeModule(repaired).exports.result, 42);
});
