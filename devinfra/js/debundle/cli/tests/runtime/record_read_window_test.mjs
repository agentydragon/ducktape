import assert from "node:assert/strict";
import { test } from "node:test";
import { runSpec } from "../../cli_fixture.mjs";

for (const entry of ["entry.mjs", "several.mjs"]) {
  test(`the record crosses only reads of the initialized root in ${entry}`, async () => {
    const { verdict, importOutput } = runSpec("record_read_window", {
      entry,
      ecmascript: true,
    });
    assert.equal(verdict.agreement, "all-budget-checkpoints");
    assert.deepEqual(verdict.modules.sort(), [entry, "main/values.mjs"].sort());
    assert.deepEqual((await importOutput()).marker, { tag: 1 });
  });
}

test("extracting the record cannot initialize an earlier read of its binding", () => {
  const { verdict } = runSpec("record_read_window", { entry: "blocked.mjs", expected: 1 });
  assert.match(verdict.reason, /cannot exchange|initializ|may throw/i);
});
