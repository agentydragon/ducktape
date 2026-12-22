import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { parseModule } from "../../../native_js/parse_module.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "named_exports");
const source = path.join(fixture, "entry.mjs");

test("both public aliases keep the moved helper across successive extractions", () => {
  const out = path.join(process.env.TEST_TMPDIR, "split");
  const ops = path.join(fixture, "operations.json");
  const verdict = JSON.parse(execFileSync(process.env.OPERATIONS, [source, ops, out]));
  assert.deepEqual(verdict.modules.toSorted(), ["base.mjs", "entry.mjs", "helper.mjs"]);
  const entry = path.join(out, "entry.mjs");
  const program = parseModule(entry).body;
  const bindings = program
    .filter((s) => s.type === "ImportDeclaration")
    .flatMap((s) => s.specifiers.map((spec) => [spec.local.name, s.source.value]));
  assert.deepEqual(Object.fromEntries(bindings), { factor: "./base.mjs", helper: "./helper.mjs" });
  const consumer = path.join(fixture, "consumer.mjs");
  const splitConsumer = path.join(out, "consumer.mjs");
  copyFileSync(consumer, splitConsumer);
  const observed = observeModule(consumer);
  assert.deepEqual(observed, {
    output: "",
    exports: { names: ["anotherName", "factor", "kept", "publicHelper"], result: [true, 42, 12, 6, 9] },
  });
  assert.deepEqual(observeModule(splitConsumer), observed);
});

test("a move cannot extract an export-list ordinal", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "export-row-"));
  const move = path.join(tmp, "move.json");
  const out = path.join(tmp, "out");
  writeFileSync(
    move,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "worker.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["worker.mjs"] },
      },
    ])
  );
  const run = spawnSync(process.env.OPERATIONS, [source, move, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, 1);
  assert.match(JSON.parse(run.stdout).reason, /unit 0/);
  assert.equal(existsSync(out), false);
});

test("a trailing export list preserves the existing literal-only commuting move", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "commuting-"));
  const input = path.join(tmp, "entry.mjs");
  const move = path.join(tmp, "move.json");
  const out = path.join(tmp, "out");
  writeFileSync(input, "const first = 1; const next = 2; export { first };");
  writeFileSync(
    move,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "worker.mjs",
        units: [1],
        importOrder: [],
        imports: { "entry.mjs": ["worker.mjs"] },
      },
    ])
  );
  execFileSync(process.env.OPERATIONS, [input, move, out]);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), { output: "", exports: { first: 1 } });
});

const defaults = path.join(import.meta.dirname, "../../fixtures", "default_expression");

test("the default snapshots the value between two named exports", () => {
  const out = path.join(process.env.TEST_TMPDIR, "default-snapshot");
  const entry = path.join(defaults, "entry.mjs");
  const verdict = JSON.parse(
    execFileSync(process.env.OPERATIONS, [entry, path.join(defaults, "operations.json"), out])
  );
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "first.mjs"]);
  const original = observeModule(entry);
  assert.deepEqual(original, { output: "", exports: { current: 2, default: 1, first: 1 } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
});

test("the default expression stays in its original module", () => {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "default-move-"));
  const move = path.join(tmp, "move.json");
  const out = path.join(tmp, "out");
  writeFileSync(
    move,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "worker.mjs",
        units: [3],
        importOrder: [],
        imports: { "entry.mjs": ["worker.mjs"] },
      },
    ])
  );
  const run = spawnSync(process.env.OPERATIONS, [path.join(defaults, "entry.mjs"), move, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, 1);
  assert.match(JSON.parse(run.stdout).reason, /default export expression at unit 3/);
  assert.equal(existsSync(out), false);
});
