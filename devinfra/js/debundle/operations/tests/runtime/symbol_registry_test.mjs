import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "symbol_registry");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));

function run(flags, moves, expectedExit) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "symbol-registry-"));
  const operations = path.join(dir, "operations.json");
  writeFileSync(
    operations,
    JSON.stringify(
      moves.map(([unit, target, requests]) => ({
        source: "entry.mjs",
        target,
        units: [unit],
        importOrder: [],
        imports: { "entry.mjs": requests },
      }))
    )
  );
  const out = path.join(dir, "out");
  const result = spawnSync(process.env.OPERATIONS, ["--placement-only", ...flags, entry, operations, out], {
    encoding: "utf8",
  });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return { verdict: JSON.parse(result.stdout), out };
}

test("the fixture logs the prologue and shares one registered symbol", () => {
  assert.deepEqual(original, { output: "prologue\ntrue true true app.element\n", exports: {} });
});

// Each `Symbol.for("app.element")` moves ahead of the prologue, so the first registration
// changes unit; the registry makes every unit see the same symbol either way. One is a
// `var`, the other a `const`.
for (const [name, moves] of [
  [
    "both registrations",
    [
      [1, "element.mjs", ["element.mjs"]],
      [2, "portal.mjs", ["element.mjs", "portal.mjs"]],
    ],
  ],
  ["the second registration alone", [[2, "portal.mjs", ["portal.mjs"]]]],
]) {
  test(`${name} move ahead of the prologue only under ecmascript`, () => {
    // The global `Symbol` or its `for` may have been replaced by earlier code.
    const refused = run([], moves, 1);
    assert.match(refused.verdict.reason, /may throw ahead of units it follows in the source/);
    assert.equal(existsSync(refused.out), false);

    const { verdict, out } = run(["--host-promise", "ecmascript"], moves, 0);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", ...moves.map(([, target]) => target)].toSorted());
    copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
    assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
  });
}

test("a key converted by user code does not move ahead", () => {
  const { verdict } = run(["--host-promise", "ecmascript"], [[3, "converted.mjs", ["converted.mjs"]]], 1);
  assert.match(verdict.reason, /unit 3 may throw ahead of units it follows in the source/);
});
