import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import { test } from "node:test";
import { runSpec } from "./cli_fixture.mjs";

for (const entry of [
  "entry.mjs",
  "reciprocal.mjs",
  "sum_over_pi.mjs",
  "branch_over_pi.mjs",
  "division_in_branch.mjs",
]) {
  test(`extracts the original initializer in ${entry}`, async () => {
    const { entry: source, verdict, ast, importOutput } = runSpec("division_pair", { entry, ecmascript: true });
    assert.deepEqual(verdict.modules.sort(), [entry, "main/angles.mjs"].sort());
    const locals = ast("main/angles.mjs").body.flatMap((s) => (s.declaration ?? s).declarations ?? []);
    const init = locals.find((d) => d.id.name === "half")?.init;
    assert.equal((init?.alternate ?? init)?.operator, "/");
    assert.deepEqual({ ...(await importOutput()) }, { ...(await import(source)) });
  });
}

test("moving the same division before its denominator would read an uninitialized binding", async () => {
  const { entry, verdict, out } = runSpec("division_pair", { entry: "dependent.mjs", ecmascript: true, expected: 1 });
  assert.deepEqual({ ...(await import(entry)) }, { half: Math.PI / 2, marker: 2 });
  assert.equal(verdict.refusal.scheduleFailure.obligationCode, "structural_non_local_allocation");
  assert.equal(existsSync(out), false);
});

test("a local Math read cannot borrow the host descriptor before initialization", async () => {
  const { entry, verdict, out } = runSpec("division_pair", { entry: "stale.mjs", ecmascript: true, expected: 1 });
  assert.deepEqual({ ...(await import(entry)) }, { half: 0.5, marker: 2 });
  assert.match(verdict.reason, /cannot exchange|import cycle|initializ/i);
  assert.equal(existsSync(out), false);
});
