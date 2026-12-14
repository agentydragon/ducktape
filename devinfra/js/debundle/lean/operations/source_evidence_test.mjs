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
