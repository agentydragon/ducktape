import assert from "node:assert/strict";
import { existsSync } from "node:fs";
import path from "node:path";
import { spawnSync } from "node:child_process";
import { test } from "node:test";

function refuse(config, source, name) {
  const modules = path.join(path.dirname(config), "modules");
  const output = path.join(process.env.TEST_TMPDIR, name);
  const result = spawnSync(
    process.env.OPERATIONS,
    ["--spec-config", config, "--modules-root", modules, "--chunk", "main=main.js", source, output],
    { encoding: "utf8" }
  );
  assert.ifError(result.error);
  assert.equal(result.signal, null, result.stderr);
  assert.equal(result.status, 1, result.stdout);
  const verdict = JSON.parse(result.stdout);
  assert.equal(verdict.status, "rejected");
  assert.equal(typeof verdict.reason, "string");
  assert.equal(existsSync(output), false);
  return verdict.selectorFailure;
}

test("no-match refusal carries its authored selector address", () => {
  const diagnostic = refuse(process.env.NO_MATCH_CONFIG, process.env.NO_MATCH_SOURCE, "no-match-output");
  assert.deepEqual(diagnostic.counts, { no_match: 1 });
  assert.equal(diagnostic.outcomes.length, 1);
  const [outcome] = diagnostic.outcomes;
  assert.equal(outcome.chunk, "main");
  assert.deepEqual(outcome.placement, {
    logical_module: "logic",
    entity: { export: "Missing" },
    selector_kind: "source_matches",
  });
  assert.equal(outcome.selector_index, 1);
  assert.equal(outcome.target_binding, "selected");
  assert.deepEqual(outcome.outcome, { kind: "no_match" });
});

test("ambiguity refusal carries at most five indexed candidate locations", () => {
  const diagnostic = refuse(process.env.AMBIGUOUS_CONFIG, process.env.AMBIGUOUS_SOURCE, "ambiguous-output");
  assert.deepEqual(diagnostic.counts, { ambiguous: 1 });
  assert.equal(diagnostic.outcomes.length, 1);
  const [outcome] = diagnostic.outcomes;
  assert.equal(outcome.chunk, "main");
  assert.equal(outcome.placement.logical_module, "logic");
  assert.equal(outcome.selector_index, 1);
  assert.equal(outcome.target_binding, "selected");
  assert.deepEqual(outcome.outcome.candidates, [
    { body_index: 1, binding: "first" },
    { body_index: 2, binding: "second" },
    { body_index: 3, binding: "third" },
    { body_index: 4, binding: "fourth" },
    { body_index: 5, binding: "fifth" },
  ]);
  assert.equal(outcome.outcome.truncated, true);
});
