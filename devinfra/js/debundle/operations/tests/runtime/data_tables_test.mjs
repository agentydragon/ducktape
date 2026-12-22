import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "data_tables");

test("allocation-only tables move to workers and keep their shared identities", () => {
  const out = path.join(process.env.TEST_TMPDIR, "tables-split");
  const run = spawnSync(
    process.env.OPERATIONS,
    [path.join(fixture, "entry.mjs"), path.join(fixture, "operations.json"), out],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "index.mjs", "tables.mjs"]);
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const original = observeModule(path.join(fixture, "consumer.mjs"));
  assert.deepEqual(original, {
    output:
      "2 true\n" +
      "true true true -1\n" +
      '[{"id":"people","items":["wave","smile"]},{"id":"nature","items":["tree"]}] true\n' +
      "3\n",
    exports: {},
  });
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});
