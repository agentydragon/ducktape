import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import { test } from "node:test";
import { runSpec } from "./cli_fixture.mjs";

for (const entry of ["entry.mjs", "reverse.mjs"]) {
  test(`splitting two aliases of a single object preserves identity in ${entry}`, async () => {
    const { verdict, importOutput } = runSpec("alias_pair", { entry });
    assert.deepEqual(verdict.modules.sort(), [entry, "main/values.mjs"].sort());
    const { kept, moved } = await importOutput();
    assert.equal(kept.tag, 7);
    assert.equal(moved, kept);
  });
}

test("lifting a read of the other alias would snapshot an uninitialized var", () => {
  const { out, verdict } = runSpec("alias_pair", { entry: "dependent.mjs", expected: 1 });
  assert.match(verdict.reason, /import cycle|cannot exchange/);
  assert.equal(existsSync(out), false);
});
