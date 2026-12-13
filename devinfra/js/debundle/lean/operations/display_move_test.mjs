import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const entry = path.join(process.env.TEST_TMPDIR, "input.mjs");
const out = path.join(process.env.TEST_TMPDIR, "out");
mkdirSync(out);
const source = `let flag = false;
let spare = false;
function commit() { flag = true; }
export { flag as selected, spare as backup, commit };`;
writeFileSync(entry, source);
execFileSync(process.env.DISPLAY_MOVE_RUNNER, [entry, out], { stdio: "inherit" });

const load = (file) => import(pathToFileURL(file).href);
const cellsSource = readFileSync(path.join(out, "cells.mjs"), "utf8");
assert.match(cellsSource, /let changed = false/);
assert.match(cellsSource, /function commit\(\) \{ changed = true; \}/);
for (const mod of [await load(entry), await load(path.join(out, "entry.mjs"))]) {
  assert.deepEqual(Object.keys(mod), ["backup", "commit", "selected"]);
  assert.equal(mod.commit.name, "commit");
  assert.equal(mod.selected, false);
  assert.equal(mod.backup, false);
  assert.equal(mod.commit(), undefined);
  assert.equal(mod.selected, true);
  assert.equal(mod.backup, false);
}

// A different cell starts out indistinguishable but misses the callback's write.
const rebound = path.join(out, "rebound.mjs");
writeFileSync(rebound, source.replace("flag as selected", "spare as selected"));
const wrong = await load(rebound);
assert.equal(wrong.selected, false);
wrong.commit();
assert.equal(wrong.selected, false);
