import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import { test } from "node:test";
import { runSpec } from "./cli_fixture.mjs";

test("division by a literal can move ahead of an independent declaration", async () => {
  const { verdict, importOutput } = runSpec("division_pair", { ecmascript: true });
  assert.deepEqual(verdict.modules.sort(), ["entry.mjs", "main/angles.mjs"]);
  const { half, marker } = await importOutput();
  assert.equal(half, Math.PI / 2);
  assert.equal(marker, 2);
});

test("moving the same division before its denominator would read an uninitialized binding", () => {
  const { verdict, out } = runSpec("division_pair", { entry: "dependent.mjs", ecmascript: true, expected: 1 });
  assert.ok(verdict.refusal.scheduleFailure);
  assert.equal(existsSync(out), false);
});
