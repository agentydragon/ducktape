import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

const tmp = process.env.TEST_TMPDIR;

function run(name, source, operations) {
  const root = mkdtempSync(path.join(tmp, `${name}-`));
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(entry, source);
  writeFileSync(log, JSON.stringify(operations));
  const result = spawnSync(process.env.OPERATIONS, [entry, log, out], { encoding: "utf8" });
  assert.ifError(result.error);
  return { entry, out, result };
}

test("retain an unresolved relative import in an uncalled function while moving another unit", () => {
  const source = `
const value = 6;
export function load() { return import("../outside.mjs"); }
console.log("value", value);
`;
  const { entry, out, result } = run("deferred-import", source, [
    { source: "entry.mjs", target: "value.mjs", units: [0] },
  ]);

  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.deepEqual(JSON.parse(result.stdout).modules.toSorted(), ["entry.mjs", "value.mjs"]);
  assert.match(readFileSync(path.join(out, "entry.mjs"), "utf8"), /import\("\.\.\/outside\.mjs"\)/);
  assert.equal(
    execFileSync(process.execPath, [entry], { encoding: "utf8" }),
    execFileSync(process.execPath, [path.join(out, "entry.mjs")], { encoding: "utf8" })
  );
});

test("stop the reference run when an unresolved import request is reached", () => {
  const source = `
const value = 6;
const load = () => import("../outside.mjs");
load();
console.log("unreachable");
`;
  const { result } = run("reached-import", source, [{ source: "entry.mjs", target: "value.mjs", units: [0] }]);

  assert.equal(result.status, 0, result.stdout + result.stderr);
  const verdict = JSON.parse(result.stdout);
  assert.deepEqual({ end: verdict.reference.end, cause: verdict.reference.cause }, { end: "stopped", cause: "model" });
  assert.match(verdict.reference.reason, /unresolved dynamic import .*outside\.mjs/);
  assert.equal(verdict.guarantees[0].coverage, "before-stop");
});
