import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import { test } from "node:test";
import { runSpec } from "./cli_fixture.mjs";

test("extracting root and an independent record preserves the intervening alias", async () => {
  const { verdict, importOutput } = runSpec("alias_local");
  assert.deepEqual(verdict.modules.sort(), ["entry.mjs", "main/values.mjs"]);
  const { copy, marker } = await importOutput();
  assert.equal(copy, 42);
  assert.deepEqual(marker, { tag: 7 });
});

test("extracting the alias preserves the intervening record", async () => {
  const { verdict, importOutput } = runSpec("alias_local", { entry: "reverse.mjs" });
  assert.deepEqual(verdict.modules.sort(), ["main/values.mjs", "reverse.mjs"]);
  const { copy, marker } = await importOutput();
  assert.deepEqual(copy, { tag: 7 });
  assert.equal(marker, 42);
});

test("extracting a read of the intervening alias would precede its initialization", () => {
  const { out, verdict } = runSpec("alias_local", { entry: "dependent.mjs", expected: 1 });
  assert.match(verdict.reason, /import cycle|cannot exchange/);
  assert.equal(existsSync(out), false);
});
