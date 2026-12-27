import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

import { runSpec } from "../../cli_fixture.mjs";

function observeInFreshNode(entry) {
  const child = spawnSync(
    process.execPath,
    [
      "--input-type=module",
      "-e",
      "const api = await import(process.argv[1]); console.log(JSON.stringify(await api.exercise()));",
      pathToFileURL(entry).href,
    ],
    { encoding: "utf8" }
  );
  assert.equal(child.status, 0, child.stderr);
  return JSON.parse(child.stdout);
}

function containsAliasWrite(node) {
  if (!node || typeof node !== "object") return false;
  if (
    node.type === "AssignmentExpression" &&
    node.left.type === "MemberExpression" &&
    node.left.property.type === "Identifier" &&
    node.left.property.name === "value"
  ) {
    return true;
  }
  return Object.values(node).some((value) =>
    Array.isArray(value) ? value.some(containsAliasWrite) : containsAliasWrite(value)
  );
}

test("an accepted saved closure split preserves alias writes, throws, and queued reads", () => {
  const { entry, out, ast, verdict } = runSpec("saved_closure", { equivalence: "all_outcomes" });
  assert.equal(verdict.status, "accepted");
  assert.ok(containsAliasWrite(ast("main/scenario.mjs")), "the split must move the writer body");

  const original = observeInFreshNode(entry);
  const emitted = observeInFreshNode(`${out}/entry.mjs`);
  const expected = {
    aliasIsCell: true,
    savedIsWriter: true,
    beforeIsOriginal: true,
    currentIsWritten: true,
    readIsWritten: true,
    currentValue: "after",
    readValue: "after",
    caughtStop: true,
    events: ["call", "write", "throw:expected", "read"],
  };
  assert.deepEqual(original, expected);
  assert.deepEqual(emitted, original);
});
