// Debundle proves that splitting the published Kanban bundle into its source files changes nothing.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readdirSync, readFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";

/** Paths below `root` with `extension`, without the extension. */
function stems(root, extension) {
  return readdirSync(root, { recursive: true })
    .filter((file) => file.endsWith(extension))
    .map((file) => file.slice(0, -extension.length))
    .sort();
}

test("every module of the spec becomes a file with no host promise", () => {
  const output = path.join(process.env.TEST_TMPDIR, "split");
  const report = path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "report.json");
  execFileSync(process.env.KANBAN_SPLIT, [output, report], { stdio: "inherit" });
  const { elapsedMs, verdict } = JSON.parse(readFileSync(report, "utf8"));
  console.log({ elapsedMs, status: verdict.status, reason: verdict.reason });

  assert.equal(verdict.status, "accepted", verdict.reason);
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.deepEqual(verdict.hostPromises ?? [], []);
  assert.deepEqual(stems(output, ".mjs"), stems(path.join(process.env.KANBAN_SPEC, "modules"), ".yaml"));
});
