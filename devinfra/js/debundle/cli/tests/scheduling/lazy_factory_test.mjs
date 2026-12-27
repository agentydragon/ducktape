import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { outputModule, runSelectorSpec } from "./yaml_spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures/lazy_factory");
const source = readFileSync(path.join(fixture, "entry.mjs"), "utf8");

function split(input, expectedExit = 0) {
  return runSelectorSpec({
    source: input,
    owners: [
      { name: "label", bindings: ["label"] },
      { name: "factory", bindings: ["factories"], imports: ["label"] },
    ],
    expectedExit,
  });
}

async function exercise(entry) {
  const { feature } = await import(pathToFileURL(entry).href);
  assert.equal(feature.calls.count, 0);
  const input = {};
  const first = feature.request(input);
  assert.equal(feature.calls.count, 1);
  assert.equal(first.input, input);
  assert.equal(first.owner, feature.table);
  assert.equal(first.label, "feature");
  assert.equal(feature.request({}), first);
  assert.equal(feature.calls.count, 1);
  return Function.prototype.toString.call(feature.table.build);
}

test("move factory methods and keep registration and the cached request in the entry", async () => {
  const { entry, out, verdict } = split(source);
  assert.equal(verdict.guarantee, "all_outcomes");
  const worker = parseModule(outputModule(out, "factory")).body;
  assert.deepEqual(
    worker.map((row) => row.type),
    ["ImportDeclaration", "VariableDeclaration", "ExportNamedDeclaration"]
  );
  assert.equal(worker[0].source.value, "./label.mjs");
  const method = worker[1].declarations[0].init.properties[0];
  assert.equal(method.key.name, "build");
  const [calls, input] = method.value.params;
  const [increment, result] = method.value.body.body;
  assert.ok(Number.isInteger(calls.b) && Number.isInteger(input.b));
  assert.notEqual(calls.b, input.b);
  assert.equal(increment.expression.argument.object.b, calls.b);
  assert.equal(result.argument.properties[1].value.b, input.b);
  const originalText = await exercise(entry);
  assert.equal(await exercise(path.join(out, "entry.mjs")), originalText);
});

test("refuse a table when its factory reads the original module URL", () => {
  const input = source.replace("owner: this", "owner: import.meta.url");
  const { verdict } = split(input, 1);
  assert.match(verdict.reason, /source-module|import\.meta/);
});
