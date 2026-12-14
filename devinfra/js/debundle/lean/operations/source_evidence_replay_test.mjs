import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";

const root = process.env.TEST_TMPDIR;
execFileSync(process.env.SOURCE_REPLAY_RUNNER, [root], { stdio: "inherit" });

assert.ok(existsSync(path.join(root, "split", "parts", "factory.mjs")));
for (const [dir, label] of [
  ["", "marker"],
  ["split", "shown"],
]) {
  const mod = await import(pathToFileURL(path.join(root, dir, "entry.mjs")).href);
  assert.equal(mod.label, label);
  assert.equal(mod.answer, 14);
  assert.equal(mod.a, "function () { /* 🌱 L */ return 7; }");
  assert.equal(mod.b, "function () { /* 🌱 R */ return 7; }");
  assert.equal(mod.custom, "override");
  assert.equal(mod.order, "gao");
}
for (const refused of ["omitted", "fuel", "stale", "tamper", "edited", "stripped", "mismatch", "earlier"]) {
  assert.equal(existsSync(path.join(root, refused)), false, refused);
}
