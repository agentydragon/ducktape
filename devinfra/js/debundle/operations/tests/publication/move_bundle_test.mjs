import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";
import { parseModule } from "../../../native_js/parse_module.mjs";

const fixtures = path.join(import.meta.dirname, "../../fixtures");
const tmp = process.env.TEST_TMPDIR;

async function runSplit(name, operations) {
  const fixture = path.join(fixtures, name);
  const source = path.join(fixture, "entry.mjs");
  const out = path.join(tmp, name);
  const result = execFileSync(process.env.OPERATIONS, [source, path.join(fixture, operations), out]);
  const verdict = JSON.parse(result);
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.guarantee, "all-outcomes");

  const imports = Object.fromEntries(
    verdict.modules.map((file) => {
      const ast = parseModule(path.join(out, file));
      return [file, ast.body.filter((s) => s.type === "ImportDeclaration").map((s) => s.source.value)];
    })
  );
  const original = await import(pathToFileURL(source));
  const entry = await import(pathToFileURL(path.join(out, "entry.mjs")));
  assert.deepEqual({ ...entry }, { ...original });
  return { out, imports, entry };
}

test("a move with omitted op moves helper into elements.mjs", async () => {
  const operation = JSON.parse(readFileSync(path.join(fixtures, "simple_move", "operation.json"), "utf8"));
  assert.equal(Object.hasOwn(operation[0], "op"), false);
  const { out, imports, entry } = await runSplit("simple_move", "operation.json");
  assert.deepEqual(imports, { "entry.mjs": ["./elements.mjs"], "elements.mjs": [] });
  const elements = await import(pathToFileURL(path.join(out, "elements.mjs")));
  assert.deepEqual({ ...elements }, { helper: 7 });
  assert.deepEqual({ ...entry }, { result: 7 });
});

test("an explicit move op is still accepted", () => {
  const fixture = path.join(fixtures, "simple_move");
  const operations = path.join(tmp, "explicit-move.json");
  const out = path.join(tmp, "explicit-move");
  writeFileSync(
    operations,
    JSON.stringify([
      {
        op: "move",
        source: "entry.mjs",
        target: "elements.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["elements.mjs"] },
      },
    ])
  );
  const accepted = spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), operations, out], {
    encoding: "utf8",
  });
  assert.equal(accepted.status, 0, accepted.stderr);
  const verdict = JSON.parse(accepted.stdout);
  assert.equal(verdict.status, "accepted");
  assert.deepEqual(verdict.modules.toSorted(), ["elements.mjs", "entry.mjs"]);
});

test("move a then b by original ordinal and execute the resulting dependency chain", async () => {
  const { imports, entry } = await runSplit("two_moves", "operations.json");
  assert.deepEqual(imports, { "entry.mjs": ["./b.mjs"], "b.mjs": ["./a.mjs"], "a.mjs": [] });
  assert.deepEqual({ ...entry }, { result: 7 });
});

test("standalone moves keep two calls to a shared counter in order", async () => {
  const { entry, imports } = await runSplit("ordered_calls", "operations.json");
  assert.deepEqual({ ...entry }, { first: 1, result: 2 });
  assert.deepEqual(imports["call.mjs"], ["./counter.mjs"]);

  // Moving just the other call instead would give the first increment to result.
  const fixture = path.join(fixtures, "ordered_calls");
  const moves = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));
  moves[1].units = [4];
  const log = path.join(tmp, "second-first.json");
  const out = path.join(tmp, "second-first");
  writeFileSync(log, JSON.stringify(moves));
  const run = spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), log, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.status, "rejected");
  const { movedUnits, crossedUnits } = verdict.refusal.scheduleFailure;
  assert.deepEqual(
    movedUnits.map(({ id }) => id),
    [4]
  );
  assert.deepEqual(
    crossedUnits.map(({ id }) => id),
    [3]
  );
  assert.equal(existsSync(out), false);
});

test("refuse a stale second move before publishing any modules", () => {
  const fixture = path.join(fixtures, "two_moves");
  const moves = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));
  moves[1].units = [0];
  const invalid = path.join(tmp, "stale.json");
  writeFileSync(invalid, JSON.stringify(moves));
  const rejectedOut = path.join(tmp, "rejected");
  const rejected = spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), invalid, rejectedOut], {
    encoding: "utf8",
  });
  assert.equal(rejected.status, 1, rejected.stderr);
  const refusal = JSON.parse(rejected.stdout);
  assert.equal(refusal.status, "rejected");
  assert.match(refusal.reason, /operation 2: move 1: source unit 0 belongs to `a.mjs`/);
  assert.equal(existsSync(rejectedOut), false);
});

for (const [name, op] of [
  ["null", null],
  ["boolean", false],
  ["number", 0],
  ["object", {}],
  ["array", []],
]) {
  test(`rejects an operation whose op is a ${name}`, () => {
    const fixture = path.join(fixtures, "simple_move");
    const operations = path.join(tmp, `invalid-op-${name}.json`);
    const out = path.join(tmp, `invalid-op-${name}`);
    writeFileSync(
      operations,
      JSON.stringify([
        {
          op,
          source: "entry.mjs",
          target: "elements.mjs",
          units: [0],
          importOrder: [],
          imports: { "entry.mjs": ["elements.mjs"] },
        },
      ])
    );
    const rejected = spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), operations, out], {
      encoding: "utf8",
    });
    assert.equal(rejected.status, 1, rejected.stderr);
    const verdict = JSON.parse(rejected.stdout);
    assert.equal(verdict.status, "rejected");
    assert.match(verdict.reason, /^operation 1: operation `op` must be a string when present$/);
    assert.equal(existsSync(out), false);
  });
}

test("rejects an unknown string op instead of interpreting it as a move", () => {
  const fixture = path.join(fixtures, "simple_move");
  const operations = path.join(tmp, "unknown-op.json");
  const out = path.join(tmp, "unknown-op");
  writeFileSync(
    operations,
    JSON.stringify([
      {
        op: "shuffle",
        source: "entry.mjs",
        target: "elements.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["elements.mjs"] },
      },
    ])
  );
  const rejected = spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), operations, out], {
    encoding: "utf8",
  });
  assert.equal(rejected.status, 1, rejected.stderr);
  const verdict = JSON.parse(rejected.stdout);
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /^operation 1: unknown operation `shuffle`$/);
  assert.equal(existsSync(out), false);
});
