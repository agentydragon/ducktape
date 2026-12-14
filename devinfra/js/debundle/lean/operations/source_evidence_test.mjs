import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const root = process.env.TEST_TMPDIR;
execFileSync(process.env.SOURCE_RUNNER, [root], { stdio: "inherit" });
const load = (file) => import(pathToFileURL(path.join(root, file)));

for (const tag of ["left", "edit"]) {
  const original = await load(tag + ".mjs");
  const moved = await load(tag + "/entry.mjs");
  const part = await load(tag + "/sub/factory.mjs");
  assert.equal(moved.read, part.api.read);
  for (const { read, text } of [original, moved]) {
    assert.equal(read(), 7);
    assert.equal(String(read), `function(){ /* 🌱 ${tag} */ return 7; }`);
    assert.equal(text, "function kept(){ return 3; }");
  }
}
assert.equal(existsSync(path.join(root, "stale")), false);

const sourceOf = (fn) => Function.prototype.toString.call(fn);
for (const tag of ["before", "change"]) {
  const original = await load(tag + ".mjs");
  const moved = await load(tag + "/entry.mjs");
  assert.equal(moved.read, (await load(tag + "/sub/factory.mjs")).api.read);
  for (const { read, kept } of [original, moved]) {
    assert.equal(read(), 7);
    assert.equal(sourceOf(read), `read /* ${tag} */ () { return 7; }`);
    assert.equal(sourceOf(kept), "function kept(){ return 3; }");
  }
}
const crossed = await load("crossed/entry.mjs");
assert.equal(sourceOf(crossed.kept), sourceOf((await load("before.mjs")).kept));
assert.notEqual(sourceOf(crossed.read), sourceOf((await load("before.mjs")).read));
