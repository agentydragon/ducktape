import assert from "node:assert/strict";
import { copyFileSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { previewAfterRefusal, strictRefusal } from "../../check_move.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "opaque_var_blocks");
const entry = path.join(fixture, "entry.mjs");

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("the fixture observes vars declared in if, try and their writers", () => {
  assert.deepEqual(original, { output: "5 20 [1,2]\n6 60\n", exports: {} });
});

test("move an if with its writer and the constants that retained if and try blocks read", () => {
  const out = path.join(process.env.TEST_TMPDIR, "split");
  const verdict = previewAfterRefusal([entry, path.join(fixture, "operations.json"), out], {
    level: "all-outcomes",
    stop: "JSON",
  });
  assert.deepEqual(verdict.modules.toSorted(), ["counter.mjs", "entry.mjs", "values.mjs"]);
  assert.deepEqual(
    { end: verdict.reference.end, cause: verdict.reference.cause, reason: verdict.reference.reason },
    { end: "stopped", cause: "reference-world", reason: "unsupported host reference JSON" }
  );
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
  assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
});

test("refuse to move an if away from the writer of its var", () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "opaque-var-blocks-"));
  const log = path.join(root, "operations.json");
  writeFileSync(
    log,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "moved.mjs",
        units: [0, 1],
        importOrder: [],
        imports: { "entry.mjs": ["moved.mjs"] },
      },
    ])
  );
  const verdict = strictRefusal([entry, log, path.join(root, "out")]);
  assert.equal(verdict.refusal.operation, 1);
  assert.match(verdict.reason, /assignment to imported binding counter/);
});
