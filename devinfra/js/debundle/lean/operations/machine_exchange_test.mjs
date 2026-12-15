import assert from "node:assert/strict";
import { execFileSync, spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

function source(writes, reverse = false) {
  const left = writes ? "const left = mark(30);" : "const left = 30;";
  const right = writes ? "const right = mark(5);" : "const right = 5;";
  const middle = "let middle = true;";
  return `
    export var live;
    export async function start() {
      live = 0;
      const delta = await Promise.resolve(2);
      live = live + left + (middle ? 5 : 0) + right + delta;
      return live;
    }
    export const result = start();
    ${(reverse ? [right, left, middle] : [left, middle, right]).join("\n")}
    export const alias = right;
    export function mark(value) { live = value; return value; }`;
}

async function observe(file, expected) {
  const api = await import(pathToFileURL(file));
  assert.equal(api.alias, 5);
  assert.equal(await api.result, expected);
  assert.equal(api.live, expected);
}

for (const writes of [false, true]) {
  test(writes ? "refuse writes observed on resume" : "exchange two literals after suspension", async () => {
    const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "machine-exchange-"));
    const entry = path.join(root, "entry.mjs");
    const operations = path.join(root, "operations.json");
    const out = path.join(root, "out");
    writeFileSync(entry, source(writes));
    writeFileSync(
      operations,
      JSON.stringify([{ source: "entry.mjs", target: "values.mjs", units: [2, 5], importOrder: ["entry.mjs"] }])
    );
    await observe(entry, writes ? 47 : 42);
    execFileSync(process.env.MACHINE_EXCHANGE, [entry, writes ? "writes" : "literals"]);
    const run = spawnSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", entry, operations, out], {
      encoding: "utf8",
    });
    assert.equal(run.status, writes ? 1 : 0, run.stdout + run.stderr);
    const verdict = JSON.parse(run.stdout);
    if (writes) {
      const control = path.join(root, "reordered.mjs");
      writeFileSync(control, source(true, true));
      await observe(control, 72);
      assert.equal(verdict.status, "rejected");
      assert.ok(verdict.refusal.scheduleFailure);
      assert.equal(existsSync(out), false);
    } else {
      assert.equal(verdict.mode, "certified-startup");
      assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
      assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "values.mjs"]);
      await observe(path.join(out, "entry.mjs"), 42);
    }
  });
}
