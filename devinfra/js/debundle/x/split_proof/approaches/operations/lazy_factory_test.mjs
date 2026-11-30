import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { dump } from "../../translation/parser.mjs";

const fixture = path.join(import.meta.dirname, "fixtures/lazy_factory");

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
}

test("move factory methods and keep registration and the cached request in the entry", async () => {
  const source = path.join(fixture, "entry.mjs");
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "factory-")), "out");
  assert.equal(split(source, path.join(fixture, "operations.json"), out, 0).status, "accepted");
  const worker = dump(readFileSync(path.join(out, "factory.mjs"), "utf8")).body;
  assert.deepEqual(
    worker.map((row) => row.type),
    ["ImportDeclaration", "VariableDeclaration", "ExportNamedDeclaration"]
  );
  assert.equal(worker[0].source.value, "./label.mjs");
  assert.equal(worker[1].declarations[0].init.properties[0].key.name, "build");
  await exercise(source);
  await exercise(path.join(out, "entry.mjs"));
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

const registrations = path.join(import.meta.dirname, "fixtures/factory_registration");

test("move complete factory installations and keep the sibling and cache in the entry", () => {
  const source = path.join(registrations, "entry.mjs");
  const consumer = path.join(registrations, "consumer.mjs");
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "registrations-")), "out");
  split(source, path.join(registrations, "operations.json"), out, 0);
  const worker = dump(readFileSync(path.join(out, "registrations.mjs"), "utf8"));
  const entry = dump(readFileSync(path.join(out, "entry.mjs"), "utf8"));
  const effects = (ast) =>
    ast.body.filter((node) => node.type === "ExpressionStatement").map((node) => node.expression);
  const [installation, registration] = effects(worker);
  assert.equal(installation.left.property.name, "build");
  assert.equal(registration.callee.property.name, "register");
  assert.deepEqual(
    effects(entry).map((expr) => expr.left.property.name),
    ["other"]
  );
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  for (const file of [consumer, emittedConsumer]) {
    const run = spawnSync(process.execPath, [file], { encoding: "utf8" });
    assert.ifError(run.error);
    assert.equal(run.status, 0, run.stderr);
  }
});

test("refuse an installation whose callback would write through a worker import", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "registration-capture-"));
  const source = path.join(root, "entry.mjs");
  const out = path.join(root, "out");
  writeFileSync(
    source,
    readFileSync(path.join(registrations, "entry.mjs"), "utf8")
      .replace('const label = "feature";', "let label = 1;")
      .replace("calls.count++;", "label++; calls.count++;")
  );
  // Step one would strand the captured writer in the entry.
  assert.match(
    split(source, path.join(registrations, "operations.json"), out, 1).reason,
    /assignment to imported binding label/
  );
  assert.equal(existsSync(out), false);
});

test("refuse a callback registration that would run with the previous receiver", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "registration-receiver-"));
  const source = path.join(root, "entry.mjs");
  const request = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    source,
    `
    export const first = {
      register(cb) { this.callback = cb; },
      configure(select) { this.current = select(); }
    };
    export const second = { register(cb) { this.callback = cb; } };
    first.configure(() => first);
    first.current = second;
    first.current.register(function () { return this; });
  `
  );
  const { first, second } = await import(pathToFileURL(source).href);
  assert.equal(first.callback, undefined);
  assert.equal(second.callback(), second);
  writeFileSync(
    request,
    JSON.stringify([
      { source: "entry.mjs", target: "tables.mjs", units: [0, 1, 2] },
      { source: "entry.mjs", target: "registration.mjs", units: [4], importOrder: ["tables.mjs"] },
    ])
  );
  assert.match(split(source, request, out, 1).reason, /operation 2: .*source order/);
  assert.equal(existsSync(out), false);
});
