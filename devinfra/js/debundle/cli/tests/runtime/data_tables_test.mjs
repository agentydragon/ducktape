import assert from "node:assert/strict";
import { copyFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runSpec } from "../../cli_fixture.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "data_tables");

test("allocation-only tables move to workers and keep their shared identities", () => {
  const { out, verdict } = runSpec("data_tables");
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/index.mjs", "main/tables.mjs"]);
  assert.equal(verdict.guarantee, "all_outcomes");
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
