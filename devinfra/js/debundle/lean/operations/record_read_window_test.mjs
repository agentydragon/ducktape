import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import { test } from "node:test";
import { runSpec } from "./cli_fixture.mjs";

test("a record crosses a read of the initialized root", async () => {
  const { verdict, importOutput } = runSpec("record_read_window");
  assert.deepEqual(verdict.modules.sort(), ["entry.mjs", "main/values.mjs"]);
  assert.deepEqual((await importOutput()).marker, { tag: 1 });
});

test("extracting the record cannot initialize an earlier read of its binding", () => {
  const { out, verdict } = runSpec("record_read_window", { entry: "blocked.mjs", expected: 1 });
  assert.match(verdict.reason, /cannot exchange|initializ|may throw/i);
  assert.equal(existsSync(out), false);
});
