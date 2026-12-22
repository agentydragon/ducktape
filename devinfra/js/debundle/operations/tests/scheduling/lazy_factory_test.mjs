import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { parseModule } from "../../../native_js/parse_module.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures/lazy_factory");

function split(source, operations, out, expectedExit) {
  const run = spawnSync(process.env.OPERATIONS, [source, operations, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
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
  const source = path.join(fixture, "entry.mjs");
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "factory-")), "out");
  assert.equal(split(source, path.join(fixture, "operations.json"), out, 0).status, "accepted");
  const worker = parseModule(path.join(out, "factory.mjs")).body;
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
  const originalText = await exercise(source);
  assert.equal(await exercise(path.join(out, "entry.mjs")), originalText);
});

test("refuse a table when its factory reads the original module URL", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "factory-context-"));
  const source = path.join(root, "entry.mjs");
  const out = path.join(root, "out");
  writeFileSync(
    source,
    readFileSync(path.join(fixture, "entry.mjs"), "utf8").replace("owner: this", "owner: import.meta.url")
  );
  assert.match(split(source, path.join(fixture, "operations.json"), out, 1).reason, /source-module|import\.meta/);
  assert.equal(existsSync(out), false);
});
