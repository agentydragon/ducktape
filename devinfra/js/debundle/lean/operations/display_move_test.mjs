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

// The host catches the callback's reason and can immediately see the write.
const abrupt = path.join(process.env.TEST_TMPDIR, "abrupt.mjs");
const thrownOut = path.join(process.env.TEST_TMPDIR, "throw");
mkdirSync(thrownOut);
writeFileSync(abrupt, source.replace("flag = true;", 'flag = true; throw "written";'));
execFileSync(process.env.DISPLAY_MOVE_RUNNER, [abrupt, thrownOut, "throw"], { stdio: "inherit" });
for (const mod of [await load(abrupt), await load(path.join(thrownOut, "entry.mjs"))]) {
  const saved = mod.commit;
  assert.equal(mod.selected, false);
  assert.throws(
    () => saved(),
    (reason) => reason === "written"
  );
  assert.equal(saved.name, "commit");
  assert.equal(mod.selected, true);
  assert.equal(mod.backup, false);
}

// Deliver the registered closure synchronously while late is uninitialized.
const early = path.join(process.env.TEST_TMPDIR, "early.mjs");
const earlyOut = path.join(process.env.TEST_TMPDIR, "early");
mkdirSync(earlyOut);
const earlySource = source.replace("flag = true; }", "flag = true; return late; } register(commit); let late = false;");
writeFileSync(early, earlySource);
execFileSync(process.env.DISPLAY_MOVE_RUNNER, [early, earlyOut, "tdz"], { stdio: "inherit" });

async function observe(file) {
  let saved;
  let result;
  globalThis.register = (fn) => {
    assert.equal(saved, undefined);
    saved = fn;
    try {
      result = fn();
    } catch (e) {
      assert.ok(e instanceof ReferenceError);
      result = e.message;
    }
  };
  try {
    const mod = await load(file);
    assert.equal(saved, mod.commit);
    assert.equal(saved.name, "commit");
    assert.equal(mod.selected, true);
    assert.equal(mod.backup, false);
    assert.equal(saved(), false);
    return result;
  } finally {
    delete globalThis.register;
  }
}

const message = await observe(early);
assert.match(message, /late/);
assert.equal(await observe(path.join(earlyOut, "entry.mjs")), message);
const swapped = path.join(process.env.TEST_TMPDIR, "swapped.mjs");
writeFileSync(
  swapped,
  earlySource.replace("register(commit); let late = false;", "let late = false; register(commit);")
);
assert.equal(await observe(swapped), false);
