import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { pathToFileURL } from "node:url";

async function checkAlias(start, retained = false) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "ordered-alias-"));
  const entry = path.join(root, "entry.mjs");
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(
    entry,
    `
    const seed = 40;
    export let twin = 40;
    const alias = seed;
    export function change() { twin = 10; }
    export var live;
    ${retained ? "export const read = () => twin;" : ""}
    ${start}`
  );
  writeFileSync(
    operations,
    JSON.stringify([{ source: "entry.mjs", target: "values.mjs", units: [0, 1, 2, 3], importOrder: [] }])
  );
  execFileSync(process.env.ORDERED_ALIAS, retained ? [entry, "retained"] : [entry]);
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
    if (retained) assert.equal(api.read(), 10);
  }
}

const body = `
  const delta = await Promise.resolve(2);
  change();
  live = alias + delta;
  return live;`;

const named = `async function start() { ${body} } export const result = start();`;

test("a suspended function reads the alias imported from the split provider", () => checkAlias(named));

test("a retained closure observes a write after its creation", () => checkAlias(named, true));

test("an inline async callee captures the alias, not its initially equal twin", () =>
  checkAlias(`export const result = (async () => { ${body} })();`));
