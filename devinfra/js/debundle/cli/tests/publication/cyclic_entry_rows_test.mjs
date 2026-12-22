import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { cpSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { runSpec } from "../../cli_fixture.mjs";

test("the first bare request chooses which member of a cycle initializes first", async () => {
  const entry = "mediated.mjs";
  const split = runSpec("realizability_init", { entry, config: "mediated.yaml" });
  const { body, sourceText } = split.ast(entry);
  const [state, helpers] = body.filter((item) => item.type === "ImportDeclaration");
  assert.deepEqual(
    [state, helpers].map((item) => [item.source.value, item.specifiers.length]),
    [
      ["./main/state.mjs", 0],
      ["./main/helpers.mjs", 0],
    ]
  );
  execFileSync(process.env.CYCLIC_ROWS, [split.entry, split.out, "state"]);
  assert.equal((await split.importOutput()).initial, "alpha-via-alpha-beta");

  // Change only the two bare requests. A fresh tree gives Node fresh module instances.
  const early = split.out + "-helpers-first";
  cpSync(split.out, early, { recursive: true });
  writeFileSync(
    path.join(early, entry),
    sourceText.slice(0, state.start) +
      sourceText.slice(helpers.start, helpers.end) +
      sourceText.slice(state.end, helpers.start) +
      sourceText.slice(state.start, state.end) +
      sourceText.slice(helpers.end)
  );
  execFileSync(process.env.CYCLIC_ROWS, [split.entry, early, "helpers"]);
  await assert.rejects(import(path.join(early, entry)), {
    name: "ReferenceError",
    message: "Cannot access 'seed' before initialization",
  });

  // Request that same order through the actual checker, without changing owners or priority.
  const { verdict } = runSpec("realizability_init", { entry, config: "helpers_first.yaml", expected: 1 });
  assert.match(verdict.reason, /cannot exchange units 0 and 1/);
});
