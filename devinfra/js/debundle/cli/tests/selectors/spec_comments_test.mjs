import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

const read = (name) => readFileSync(new URL(`../../${name}`, import.meta.url), "utf8");

// The rule ran Operations on fixtures/spec_comments; its reread check admitted these comments.
test("lean_debundle writes each kind of authored spec comment in place", async () => {
  const verdict = JSON.parse(read("spec_comments_split.json"));
  assert.equal(verdict.status, "accepted");

  const scale = read("spec_comments_split/main/math/scale.mjs");
  // Module comment: a multi-line `|` scalar with a blank line and `*/`, then a blank line.
  assert.ok(
    scale.startsWith("// Scaling helpers.\n//\n// This paragraph ends with */ and stays one comment.\n\n"),
    scale
  );
  // Binding annotation comment: directly above the declaration; its `note:` is not emitted.
  assert.match(scale, /\n\/\/ Multiplies by the unit\.\nconst scale = /);
  assert.doesNotMatch(scale, /YAML-only/);

  const record = read("spec_comments_split/main/events/record.mjs");
  // Claim-statement comment: directly above the claimed statement.
  assert.match(record, /\n\/\/ Startup marker\.\nrecord\("ready"\);\n/);

  const input = await import("../../fixtures/spec_comments/entry.mjs");
  const emitted = await import("../../spec_comments_split/entry.mjs");
  assert.deepEqual(Object.keys(emitted), Object.keys(input));
  assert.equal(emitted.scale(5), input.scale(5));
  assert.deepEqual(emitted.events, input.events);
});
