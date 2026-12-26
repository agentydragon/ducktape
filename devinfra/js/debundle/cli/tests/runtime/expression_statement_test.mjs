import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { standardBuiltins } from "../../check_move.mjs";

function split(source, operations, out, expectedExit, flags = []) {
  const run = spawnSync(process.env.DEBUNDLE, [...flags, source, operations, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
}

const registrations = path.join(import.meta.dirname, "../../fixtures/factory_registration");
const accessorOrder = path.join(registrations, "accessor_order");

test("move complete factory installations and keep the sibling and cache in the entry", () => {
  const source = path.join(registrations, "entry.mjs");
  const consumer = path.join(registrations, "consumer.mjs");
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "registrations-")), "out");
  split(source, path.join(registrations, "operations.json"), out, 0);
  const worker = parseModule(path.join(out, "registrations.mjs"));
  const entry = parseModule(path.join(out, "entry.mjs"));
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

test("keep native captured accessor registrations in same-target key order", () => {
  const source = path.join(accessorOrder, "entry.mjs");
  const consumer = path.join(accessorOrder, "consumer.mjs");
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "accessor-order-")), "out");
  const verdict = split(source, path.join(accessorOrder, "operations.json"), out, 0, standardBuiltins);
  assert.equal(verdict.status, "accepted");
  assert.ok(existsSync(path.join(out, "accessors.mjs")));
  const emittedConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, emittedConsumer);
  for (const file of [consumer, emittedConsumer]) {
    const run = spawnSync(process.execPath, [file], { encoding: "utf8" });
    assert.ifError(run.error);
    assert.equal(run.status, 0, run.stderr);
  }
});

test("refuse reversing registrations that mutate the same registry", () => {
  const source = path.join(accessorOrder, "entry.mjs");
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "reversed-accessor-order-"));
  const request = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    request,
    JSON.stringify([
      {
        op: "batch",
        imports: { "entry.mjs": ["accessors.mjs", "second.mjs", "first.mjs"] },
        moves: [
          { source: "entry.mjs", target: "accessors.mjs", units: [0, 1], importOrder: [] },
          {
            source: "entry.mjs",
            target: "first.mjs",
            units: [2],
            importOrder: ["accessors.mjs", "entry.mjs"],
          },
          {
            source: "entry.mjs",
            target: "second.mjs",
            units: [3],
            importOrder: ["accessors.mjs", "entry.mjs"],
          },
        ],
      },
    ])
  );
  const verdict = split(source, request, out, 1, standardBuiltins);
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(existsSync(out), false);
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

test("move a chained callback registration after its receiver is selected", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "registration-receiver-"));
  const source = path.join(root, "entry.mjs");
  const request = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    source,
    `
    const first = { register(cb) { this.callback = cb; } };
    const second = { register(cb) { this.callback = cb; } };
    first.current = first;
    first.current = second;
    first?.current.register?.(function () { return this; });
    export { first, second };
  `
  );
  const { first, second } = await import(pathToFileURL(source).href);
  assert.equal(first.callback, undefined);
  assert.equal(second.callback(), second);
  const inOrder = path.join(root, "in-order");
  writeFileSync(
    request,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "registration.mjs",
        units: [0, 1, 2, 3, 4],
        importOrder: [],
        imports: { "entry.mjs": ["registration.mjs"] },
      },
    ])
  );
  assert.equal(split(source, request, inOrder, 0).status, "accepted");
  const moved = await import(pathToFileURL(path.join(inOrder, "entry.mjs")).href);
  assert.equal(moved.first.callback, undefined);
  assert.equal(moved.second.callback(), moved.second);
  // Moving only the registration across the preceding write would install the callback on first.
  writeFileSync(
    request,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "tables.mjs",
        units: [0, 1, 2],
        importOrder: [],
        imports: { "entry.mjs": ["tables.mjs"] },
      },
      {
        source: "entry.mjs",
        target: "registration.mjs",
        units: [4],
        importOrder: ["tables.mjs"],
        imports: { "entry.mjs": ["tables.mjs", "registration.mjs"] },
      },
    ])
  );
  const refused = split(source, request, out, 1);
  assert.ok(refused.refusal.scheduleFailure, refused.reason);
  assert.equal(existsSync(out), false);
});

const expressions = path.join(import.meta.dirname, "../../fixtures/expression_statements");

for (const [file, exportName] of [
  ["entry.mjs", "answer"],
  ["consumer.mjs", "result"],
]) {
  test(`move a bare call, property write and destructuring assignment from ${file}`, () => {
    const source = path.join(expressions, file);
    const host = path.join(expressions, "host.mjs");
    const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "expressions-")), "out");
    let request = path.join(expressions, "operations.json");
    if (file === "consumer.mjs") {
      request = path.join(path.dirname(out), "consumer-operations.json");
      writeFileSync(
        request,
        JSON.stringify([
          {
            source: "entry.mjs",
            target: "effects.mjs",
            units: [0, 1, 2, 3],
            importOrder: [],
            imports: { "entry.mjs": ["effects.mjs"], "consumer.mjs": ["entry.mjs"] },
          },
        ])
      );
    }
    split(source, request, out, 0, ["--placement-only"]);
    const effects = parseModule(path.join(out, "effects.mjs"))
      .body.filter((node) => node.type === "ExpressionStatement")
      .map((node) => node.expression);
    assert.equal(effects[0].callee.name, "record");
    assert.equal(effects[1].left.property.name, "value");
    assert.equal(effects[2].left.type, "ObjectPattern");
    const original = observeModule(source, host);
    assert.deepEqual(original, {
      output: "record 7\nwrite value 8\nread value\nwrite copied 19\n",
      exports: { [exportName]: 7 },
    });
    assert.deepEqual(observeModule(path.join(out, file), host), original);
  });
}

test("keep a worker containing only a bare call reachable through a side-effect import", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "side-effect-import-"));
  const source = path.join(root, "entry.mjs");
  const request = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(source, "record(7); export const answer = 7;");
  writeFileSync(
    request,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "record.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["record.mjs"] },
      },
    ])
  );
  split(source, request, out, 0, ["--placement-only"]);
  const entry = path.join(out, "entry.mjs");
  const imports = parseModule(entry).body.filter((node) => node.type === "ImportDeclaration");
  assert.deepEqual(
    imports.map((node) => [node.source.value, node.specifiers]),
    [["./record.mjs", []]]
  );
  assert.deepEqual(observeModule(entry, path.join(expressions, "host.mjs")), {
    output: "record 7\n",
    exports: { answer: 7 },
  });
});

test("refuse moving an observable write before a bare call", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "early-write-"));
  const request = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    request,
    JSON.stringify([
      { source: "entry.mjs", target: "seed.mjs", units: [0], importOrder: [], imports: { "entry.mjs": ["seed.mjs"] } },
      {
        source: "entry.mjs",
        target: "writer.mjs",
        units: [2],
        importOrder: ["seed.mjs"],
        imports: { "entry.mjs": ["seed.mjs", "writer.mjs"] },
      },
    ])
  );
  const refused = split(path.join(expressions, "entry.mjs"), request, out, 1);
  assert.ok(refused.refusal.scheduleFailure, refused.reason);
  assert.equal(existsSync(out), false);
});

for (const [statement, reason] of [
  ['record(eval("answer"));', /direct `eval`/],
  ["record(import.meta.url);", /unit 0 uses import\(\) or import\.meta and must stay/],
]) {
  test(`refuse moving ${statement}`, () => {
    const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "refused-expression-"));
    const source = path.join(root, "entry.mjs");
    const request = path.join(root, "operations.json");
    const out = path.join(root, "out");
    writeFileSync(source, `${statement} export const answer = 7;`);
    writeFileSync(
      request,
      JSON.stringify([
        {
          source: "entry.mjs",
          target: "effects.mjs",
          units: [0],
          importOrder: [],
          imports: { "entry.mjs": ["effects.mjs"] },
        },
      ])
    );
    assert.match(split(source, request, out, 1).reason, reason);
    assert.equal(existsSync(out), false);
  });
}
