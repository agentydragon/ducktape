import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

const fixture = path.join(import.meta.dirname, "../../fixtures/template_provider_first");

const probe = `
const entry = await import(process.argv[1]);
console.log(entry.result.map((f) => f()).join(" "));
`;

function observe(tree) {
  return execFileSync(
    process.execPath,
    ["--input-type=module", "-e", probe, pathToFileURL(path.join(tree, "entry.mjs")).href],
    { encoding: "utf8" }
  );
}

// Every tagged template site leaves the entry. The untouched provider of the tag
// is an opaque stand-in, and the model's template objects still run first.
test("move every tagged template site out of the entry", () => {
  const out = path.join(process.env.TEST_TMPDIR, "split");
  const run = spawnSync(
    process.env.OPERATIONS,
    [path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out],
    { encoding: "utf8" }
  );
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.deepEqual(JSON.parse(run.stdout).modules.toSorted(), ["entry.mjs", "templates.mjs", "vendor.js"]);
  const original = observe(fixture);
  assert.equal(original, "a|b:1 c|d:2\n");
  assert.equal(observe(out), original);
});
