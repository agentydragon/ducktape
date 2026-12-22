import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

import { certify } from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures/retained_requests");

// The third move takes the entry's last read of `first` into third.mjs. The entry
// still requests `first.mjs` before `second.mjs`, so the two effects keep their order.
test("an importer keeps an earlier request whose last named use moved into third.mjs", async () => {
  const out = path.join(process.env.TEST_TMPDIR, "split");
  const verdict = certify(path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "first.mjs", "second.mjs", "shared.mjs", "third.mjs"]);
  const entry = readFileSync(path.join(out, "entry.mjs"), "utf8");
  assert.match(entry, /import\s+"\.\/first\.mjs"[\s\S]*"\.\/second\.mjs"/);
  const thirdModule = readFileSync(path.join(out, "third.mjs"), "utf8");
  assert.match(thirdModule, /import\s*\{[^}]*\bfirst\b[^}]*\}\s*from\s*"\.\/first\.mjs"/);
  for (const tree of [fixture, out]) {
    const { order, second, third } = await import(path.join(tree, "entry.mjs"));
    assert.deepEqual(order, ["first", "second", "entry"]);
    assert.deepEqual([second, third], [2, 3]);
  }
});

function splitLastUse({ batch = false, graph = false, imports, blockers = false, flags = [] } = {}) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "last-use-"));
  const entry = path.join(root, "entry.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "split");
  writeFileSync(
    entry,
    blockers
      ? `
    const table = new WeakMap([]);
    const key = new WeakMap([]);
    const barrier = new WeakMap([]);
    const alias = (new WeakMap([]), table);
    export const pair = [key, alias, barrier];
  `
      : `
    const table = new WeakMap([]);
    const key = { id: 7 };
    const alias = table;
    export const pair = [key, alias];
  `
  );
  const move = (target, unit, importOrder) => ({ source: "entry.mjs", target, units: [unit], importOrder });
  const last = move("alias.mjs", blockers ? 3 : 2, ["table.mjs"]);
  const table = move("table.mjs", 0, []);
  const tableImports = { "entry.mjs": ["table.mjs"] };
  writeFileSync(
    operations,
    JSON.stringify([
      graph ? { op: "batch", moves: [table], imports: tableImports } : { ...table, imports: tableImports },
      { ...move("key.mjs", 1, []), imports: { "entry.mjs": ["table.mjs", "key.mjs"] } },
      batch ? { op: "batch", moves: [last], imports } : { ...last, imports },
    ])
  );
  const result = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", ...flags, entry, operations, out], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  return { entry, out, status: result.status, verdict: JSON.parse(result.stdout) };
}

for (const [name, options] of [
  ["standalone", {}],
  ["graph", { graph: true }],
  ["batch", { batch: true }],
]) {
  test(name + " reports the blocker for the declared key-before-alias order", () => {
    const { out, status, verdict } = splitLastUse({
      ...options,
      blockers: true,
      imports: { "entry.mjs": ["key.mjs", "alias.mjs"] },
    });
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.equal(existsSync(out), false);
    assert.equal(verdict.refusal.operation, 3, JSON.stringify(verdict));
    const { scheduleFailure } = verdict.refusal;
    assert.deepEqual(
      scheduleFailure.namedUnits.map(({ id }) => id),
      [0, 1],
      JSON.stringify(verdict.refusal)
    );
    assert.equal(scheduleFailure.candidateOrder.find((row) => row.module === "table.mjs").firstImporter, "alias.mjs");
    const entry = (failure) => failure.candidateOrder.find((row) => row.module === "entry.mjs");
    assert.deepEqual(entry(scheduleFailure).requests, [
      { index: 0, module: "key.mjs" },
      { index: 1, module: "alias.mjs" },
    ]);
  });
}

test("requesting table first exposes the later barrier before alias", () => {
  const { out, status, verdict } = splitLastUse({
    blockers: true,
    imports: { "entry.mjs": ["table.mjs", "key.mjs", "alias.mjs"] },
  });
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.refusal.operation, 3);
  assert.equal(existsSync(out), false);
  const { scheduleFailure } = verdict.refusal;
  assert.deepEqual(
    scheduleFailure.namedUnits.map(({ id }) => id),
    [2, 3]
  );
  const alias = scheduleFailure.candidateOrder.find(({ module }) => module === "alias.mjs");
  assert.equal(alias.firstImporter, "entry.mjs");
  const entry = scheduleFailure.candidateOrder.find(({ module }) => module === "entry.mjs");
  assert.deepEqual(entry.requests, [{ index: 2, module: "alias.mjs" }]);
});

test("declared imports can require a weaker order", () => {
  const { out, status, verdict } = splitLastUse({ imports: { "entry.mjs": ["key.mjs", "alias.mjs"] } });
  assert.equal(status, 1, JSON.stringify(verdict));
  assert.equal(verdict.guarantee, "up-to-stop", JSON.stringify(verdict));
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup, undefined);
  assert.match(verdict.allOutcomesFailure.reason, /cannot exchange units 0 and 1/);
  assert.equal(existsSync(out), false);
});

test("a batch declaring key before alias produces a preview only", async () => {
  const plan = { batch: true, imports: { "entry.mjs": ["key.mjs", "alias.mjs"] } };
  const strict = splitLastUse(plan);
  assert.equal(strict.status, 1, JSON.stringify(strict.verdict));
  assert.equal(strict.verdict.reference.end, "normal");
  assert.equal(strict.verdict.guarantee, "up-to-stop");
  assert.match(strict.verdict.reason, /startup requires all-outcomes/);
  assert.equal(existsSync(strict.out), false);

  const preview = splitLastUse({ ...plan, flags: ["--placement-only"] });
  assert.equal(preview.status, 0, JSON.stringify(preview.verdict));
  assert.equal(preview.verdict.mode, "placement-only");
  assert.equal(preview.verdict.guarantees.at(-1).level, "up-to-stop");
  assert.equal(preview.verdict.certificateStartup, undefined);
  const { pair } = await import(path.join(preview.out, "entry.mjs"));
  assert.equal(pair[0].id, 7);
  assert.equal(pair[1].has(pair[0]), false);
});

for (const [name, options] of [
  ["batch", { batch: true }],
  ["graph move", { graph: true }],
  ["standalone move", {}],
]) {
  test(name + " keeps the exact schedule after moving the last use", async () => {
    const { entry, out, status, verdict } = splitLastUse({
      ...options,
      imports: { "entry.mjs": ["table.mjs", "key.mjs", "alias.mjs"] },
    });
    assert.equal(status, 0, JSON.stringify(verdict));
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.deepEqual(
      verdict.guarantees.map(({ operation, level }) => [operation, level]),
      [
        [1, "all-outcomes"],
        [2, "all-outcomes"],
        [3, "all-outcomes"],
      ]
    );
    assert.equal(verdict.allOutcomesFailure, undefined);
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /"\.\/table\.mjs"[\s\S]*"\.\/key\.mjs"/);
    for (const file of [entry, path.join(out, "entry.mjs")]) {
      const { pair } = await import(file);
      assert.equal(pair[0].id, 7);
      assert.equal(pair[1].has(pair[0]), false);
    }
  });
}
