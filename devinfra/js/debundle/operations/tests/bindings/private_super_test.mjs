import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "private_super");
const operations = JSON.parse(readFileSync(path.join(fixture, "operations.json"), "utf8"));

function move(operationList) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "private-super-"));
  const log = path.join(root, "operations.json");
  writeFileSync(log, JSON.stringify(operationList));
  const out = path.join(root, "out");
  const run = spawnSync(process.env.OPERATIONS, [path.join(fixture, "entry.mjs"), log, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  return { out, status: run.status, verdict: JSON.parse(run.stdout), log: run.stdout + run.stderr };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("the fixture observes super from private methods and accessors, before and after patching the parent", () => {
  assert.deepEqual(original, {
    output: "made? 4,base! 4 6\nmade? 4,base! 4 6 base! 4 6 made? 4\npatched! 7 6 remade? 6\n",
    exports: {},
  });
});

test("a subclass using super in private members moves after its parent", () => {
  const { out, status, verdict, log } = move(operations);
  assert.equal(status, 0, log);
  assert.deepEqual(verdict.modules.toSorted(), ["base.mjs", "child.mjs", "entry.mjs", "log.mjs"]);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("refuse moving the subclass ahead of the parent that stays behind", () => {
  const [log] = operations;
  const { out, status, verdict } = move([
    log,
    {
      source: "entry.mjs",
      target: "child.mjs",
      units: [2],
      importOrder: ["log.mjs", "entry.mjs"],
      imports: { "entry.mjs": ["log.mjs", "child.mjs"] },
    },
  ]);
  assert.equal(status, 1);
  assert.match(verdict.reason, /^operation 2: .*cannot exchange units 1 and 2/);
  assert.equal(existsSync(out), false);
});
