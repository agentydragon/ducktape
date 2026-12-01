import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "fixtures/template_provider_first");

const probe = `
const entry = await import(process.argv[1]);
console.log(entry.label(), entry.limit);
`;

function observe(tree) {
  return execFileSync(
    process.execPath,
    ["--input-type=module", "-e", probe, pathToFileURL(path.join(tree, "entry.mjs")).href],
    { encoding: "utf8" }
  );
}

// The entry's only tagged template moves into a worker the entry imports after an
// untouched module, which lowers as an opaque stand-in that may throw. The model's
// template objects still run first in both layouts.
test("move the entry's only tagged template site behind an opaque stand-in", () => {
  const out = path.join(process.env.TEST_TMPDIR, "split");
  const run = spawnSync(
    process.env.OPERATIONS,
    [path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out],
    { encoding: "utf8" }
  );
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.deepEqual(JSON.parse(run.stdout).modules.toSorted(), ["entry.mjs", "labels/label.mjs", "vendor.mjs"]);
  const original = observe(fixture);
  assert.equal(original, "vendor\nentry a|b:1 2\na|b:1 2\n");
  assert.equal(observe(out), original);
});
