import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { standardBuiltins } from "../../check_move.mjs";

// A fresh process for each import: each fixture mutates its realm's Object.
function observe(entry) {
  const url = JSON.stringify(pathToFileURL(entry).href);
  const run = spawnSync(
    process.execPath,
    ["--input-type=module", "-e", `import { result } from ${url}; console.log(JSON.stringify(result));`],
    { encoding: "utf8" }
  );
  assert.equal(run.status, 0, run.stderr);
  return JSON.parse(run.stdout);
}

for (const name of process.env.FIXTURES.split(",")) {
  const fixture = path.join(import.meta.dirname, "../../fixtures", "writable_intrinsic", name);
  const entry = path.join(fixture, "entry.mjs");
  const expected = observe(entry);
  assert.equal(expected, 7);
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "writable-intrinsic-")), "split");
  const cli = spawnSync(
    process.env.DEBUNDLE,
    [...standardBuiltins, entry, path.join(fixture, "operations.json"), out],
    { encoding: "utf8" }
  );
  const verdict = JSON.parse(cli.stdout);
  if (verdict.status === "rejected") {
    assert.equal(cli.status, 1, cli.stderr);
    assert.equal(existsSync(out), false, "a refusal must leave no published split");
    console.log("refused:", verdict.reason);
  } else {
    assert.equal(cli.status, 0, cli.stderr);
    assert.equal(verdict.status, "accepted");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    const actual = observe(path.join(out, "entry.mjs"));
    console.log(
      JSON.stringify({
        original: expected,
        emitted: actual,
        reference: verdict.reference,
        guarantees: verdict.guarantees,
      })
    );
    assert.deepEqual(actual, expected, "published split changed the exported result");
  }
}
