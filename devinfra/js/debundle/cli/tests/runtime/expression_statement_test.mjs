import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { observeModule } from "../../../testing/observe_module.mjs";
import { parseModule } from "../../../native_js/parse_module.mjs";
import { debundle } from "../../check_move.mjs";
import { binding, sourceMatch, specArgs, stageSpec } from "./selector_spec.mjs";

const ecmascript = { builtins: ["ecmascript"] };

const registrations = path.join(import.meta.dirname, "../../fixtures/factory_registration");
const accessorOrder = path.join(registrations, "accessor_order");

test("move complete factory installations and keep the sibling and cache in the entry", () => {
  const source = path.join(registrations, "entry.mjs");
  const consumer = path.join(registrations, "consumer.mjs");
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "registrations-")), "out");
  const text = readFileSync(source, "utf8");
  const selectors = [
    sourceMatch(
      "table.build = function (calls, input) {\n  calls.count++;\n  return { owner: this, input, label };\n};"
    ),
    sourceMatch('table.register("inline", function (input) {\n  return { owner: this, input, label };\n});'),
  ];
  const spec = stageSpec(text, [], {
    owners: { table: [binding("label"), binding("table")], registrations: selectors },
    ownerImportsByName: { registrations: [{ module: "table" }] },
  });
  const verdict = debundle(specArgs(spec, [], out));
  assert.equal(verdict.status, "accepted");
  const worker = parseModule(path.join(out, "main", "registrations.mjs"));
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
  const text = readFileSync(source, "utf8");
  const selectors = [
    binding("defineProperty"),
    binding("registry"),
    sourceMatch(
      'defineProperty(registry, "first", {\n  get() {\n    return later;\n  },\n  enumerable: true,\n  configurable: true,\n});'
    ),
    sourceMatch(
      'defineProperty(registry, "second", {\n  get() {\n    return later;\n  },\n  enumerable: true,\n  configurable: true,\n});'
    ),
  ];
  const spec = stageSpec(text, selectors, { owner: "accessors", ownerImports: [{ chunk: "main" }], host: ecmascript });
  const verdict = debundle(specArgs(spec, [], out));
  assert.equal(verdict.status, "accepted");
  assert.ok(existsSync(path.join(out, "main", "accessors.mjs")));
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
  const out = path.join(root, "out");
  const text = readFileSync(source, "utf8");
  const spec = stageSpec(text, [], {
    host: ecmascript,
    owners: {
      accessors: [binding("defineProperty"), binding("registry")],
      second: [
        sourceMatch(
          'defineProperty(registry, "second", {\n  get() {\n    return later;\n  },\n  enumerable: true,\n  configurable: true,\n});'
        ),
      ],
      first: [
        sourceMatch(
          'defineProperty(registry, "first", {\n  get() {\n    return later;\n  },\n  enumerable: true,\n  configurable: true,\n});'
        ),
      ],
    },
    ownerImportsByName: {
      accessors: [{ chunk: "main" }],
      second: [{ module: "accessors" }, { chunk: "main" }],
      first: [{ module: "accessors" }, { chunk: "main" }],
    },
  });
  const verdict = debundle(specArgs(spec, [], out), 1);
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
  const text = readFileSync(source, "utf8");
  const spec = stageSpec(text, [], {
    owners: {
      table: [binding("label"), binding("table")],
      registrations: [
        sourceMatch(
          "table.build = function (calls, input) {\n  label++; calls.count++;\n  return { owner: this, input, label };\n};"
        ),
        sourceMatch('table.register("inline", function (input) {\n  return { owner: this, input, label };\n});'),
      ],
    },
    ownerImportsByName: { registrations: [{ module: "table" }] },
  });
  const verdict = debundle(specArgs(spec, [], out), 1);
  assert.match(verdict.reason, /assignment to imported binding label/);
  assert.equal(existsSync(out), false);
});

test("refuse a registration selector without its required table dependency", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "registration-receiver-"));
  const source = path.join(root, "entry.mjs");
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
  const registration = "first?.current.register?.(function () { return this; });";
  const selectors = [
    binding("first"),
    binding("second"),
    sourceMatch("first.current = first;"),
    sourceMatch("first.current = second;"),
    sourceMatch(registration),
  ];
  const safe = stageSpec(readFileSync(source, "utf8"), selectors, { owner: "registration" });
  assert.equal(debundle(specArgs(safe, [], inOrder)).status, "accepted");
  const moved = await import(pathToFileURL(path.join(inOrder, "entry.mjs")).href);
  assert.equal(moved.first.callback, undefined);
  assert.equal(moved.second.callback(), moved.second);
  // Moving only the registration across the preceding write would install the callback on first.
  const refusedSpec = stageSpec(readFileSync(source, "utf8"), [], {
    owners: {
      registration: [sourceMatch(registration)],
      tables: [
        binding("first"),
        binding("second"),
        sourceMatch("first.current = first;"),
        sourceMatch("first.current = second;"),
      ],
    },
  });
  const refused = debundle(specArgs(refusedSpec, [], out), 1);
  assert.match(refused.reason, /missing main\/tables\.mjs/);
  assert.equal(existsSync(out), false);
});

const expressions = path.join(import.meta.dirname, "../../fixtures/expression_statements");

test("move a bare call, property write and destructuring assignment with YAML selectors", () => {
  const source = path.join(expressions, "entry.mjs");
  const host = path.join(expressions, "host.mjs");
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "expressions-"));
  const out = path.join(root, "out");
  const spec = stageSpec(
    readFileSync(source, "utf8"),
    [
      binding("seed"),
      sourceMatch("record(seed);"),
      sourceMatch("observer.value = seed + 1;"),
      sourceMatch("({ value: observer.copied } = observer);"),
    ],
    { owner: "effects" }
  );
  const verdict = debundle(specArgs(spec, ["--placement-only"], out));
  assert.equal(verdict.status, "accepted");
  const effects = parseModule(path.join(out, "main", "effects.mjs"))
    .body.filter((node) => node.type === "ExpressionStatement")
    .map((node) => node.expression);
  assert.equal(effects[0].callee.name, "record");
  assert.equal(effects[1].left.property.name, "value");
  assert.equal(effects[2].left.type, "ObjectPattern");
  const original = observeModule(source, host);
  assert.deepEqual(original, {
    output: "record 7\nwrite value 8\nread value\nwrite copied 19\n",
    exports: { answer: 7 },
  });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), original);
  const consumer = path.join(out, "consumer.mjs");
  copyFileSync(path.join(expressions, "consumer.mjs"), consumer);
  assert.deepEqual(observeModule(consumer, host), {
    output: original.output,
    exports: { result: 7 },
  });
});

test("keep a worker containing only a bare call reachable through a side-effect import", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "side-effect-import-"));
  const source = path.join(root, "entry.mjs");
  const out = path.join(root, "out");
  writeFileSync(source, "record(7); export const answer = 7;");
  const spec = stageSpec(readFileSync(source, "utf8"), [sourceMatch("record(7);")], { owner: "record" });
  debundle(specArgs(spec, ["--placement-only"], out));
  const entry = path.join(out, "entry.mjs");
  const imports = parseModule(entry).body.filter((node) => node.type === "ImportDeclaration");
  assert.deepEqual(
    imports.map((node) => [node.source.value, node.specifiers]),
    [["./main/record.mjs", []]]
  );
  assert.deepEqual(observeModule(entry, path.join(expressions, "host.mjs")), {
    output: "record 7\n",
    exports: { answer: 7 },
  });
});

test("refuse moving an observable write before a bare call", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "early-write-"));
  const out = path.join(root, "out");
  const source = readFileSync(path.join(expressions, "entry.mjs"), "utf8");
  const spec = stageSpec(source, [], {
    owners: {
      seed: [binding("seed")],
      writer: [sourceMatch("observer.value = seed + 1;")],
    },
    ownerImportsByName: { writer: [{ module: "seed" }] },
  });
  const refused = debundle(specArgs(spec, ["--placement-only"], out), 1);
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
    const out = path.join(root, "out");
    writeFileSync(source, `${statement} export const answer = 7;`);
    const spec = stageSpec(readFileSync(source, "utf8"), [sourceMatch(statement)], { owner: "effects" });
    assert.match(debundle(specArgs(spec, [], out), 1).reason, reason);
    assert.equal(existsSync(out), false);
  });
}
