import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

test("a suspended function reads the alias imported from the split provider", async () => {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "ordered-alias-"));
  const entry = path.join(root, "entry.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    entry,
    `
    const seed = 40;
    export const twin = 10;
    const alias = seed;
    export var live;
    async function start() {
      const delta = await Promise.resolve(2);
      live = alias + delta;
      return live;
    }
    export const result = start();`
  );
  writeFileSync(
    operations,
    JSON.stringify([{ source: "entry.mjs", target: "values.mjs", units: [0, 1, 2], importOrder: [] }])
  );
  execFileSync(process.env.ORDERED_ALIAS, [entry]);
  const verdict = JSON.parse(
    execFileSync(process.env.OPERATIONS, ["--host-promise", "ecmascript", entry, operations, out], { encoding: "utf8" })
  );
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "values.mjs"]);
  for (const file of [entry, path.join(out, "entry.mjs")]) {
    const api = await import(pathToFileURL(file));
    assert.equal(await api.result, 42);
    assert.equal(api.live, 42);
    assert.equal(api.twin, 10);
  }
});
