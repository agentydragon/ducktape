import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "lone_surrogate");

test("strings with isolated surrogates move and keep their exact code units", () => {
  const out = path.join(process.env.TEST_TMPDIR, "lone-surrogate-split");
  const run = spawnSync(
    process.env.OPERATIONS,
    [path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "high.mjs", "patterns.mjs"]);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const original = observeModule(path.join(fixture, "consumer.mjs"));
  assert.deepEqual(original, {
    output:
      "5 8 19 true plain\n" +
      "5b d800 2d dbff 5d | 5c 5c 5b 5e d800 2d dfff 5d | " +
      "28 5c 5c 5b 61 2d 7a 5d 2b 7c 5c 5c 5b 5e d800 2d dfff 5d 29 | 5c 5c 5b 61 2d 7a 5d 2b | plain\n" +
      "true false true\n",
    exports: {},
  });
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});
