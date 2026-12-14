import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { strictRefusal } from "./check_move.mjs";

const root = process.env.TEST_TMPDIR;
execFileSync(process.env.SOURCE_REPLAY_RUNNER, [root], { stdio: "inherit" });

// Production still refuses the same input and move/rename log.
const log = path.join(root, "move.json");
writeFileSync(
  log,
  JSON.stringify([
    { source: "entry.mjs", target: "parts/factory.mjs", units: [1] },
    { op: "rename", module: "entry.mjs", binding: "marker", to: "shown" },
  ])
);
const refused = strictRefusal([path.join(root, "entry.mjs"), log, path.join(root, "strict")]);
assert.equal(refused.reference.end, "stopped");
assert.equal(refused.reference.reason, "unimplemented host function %Function.prototype.toString%");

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
const captured = await import(pathToFileURL(path.join(root, "capture", "entry.mjs")).href);
assert.equal(captured.read(), 7);
assert.equal(Function.prototype.toString.call(captured.read), "function () { return initial; }");
assert.equal(captured.sibling, "function () { /* 🌱 R */ return 7; }");
for (const name of [
  "omitted",
  "fuel",
  "stale",
  "tamper",
  "edited",
  "wrong",
  "stripped",
  "mismatch",
  "earlier",
  "capture-edited",
  "stale-graph",
]) {
  assert.equal(existsSync(path.join(root, name)), false, name);
}

const allocation = await import(pathToFileURL(path.join(root, "allocation", "entry.mjs")).href);
assert.notEqual(allocation.a, allocation.b);
assert.deepEqual([allocation.a(), allocation.b(), allocation.c()], [7, 9, 7]);
assert.equal(allocation.leftText, "function () { /* A */ return value; }");
assert.equal(allocation.b.toString(), allocation.leftText);
assert.equal(allocation.rightText, "function () { /* B */ return value; }");
assert.equal(allocation.first, allocation.leftText);
assert.equal(allocation.repeat, allocation.leftText);
assert.equal(allocation.fresh(), 11);
assert.equal(allocation.refs[0], allocation.fresh);
assert.equal(allocation.refs[1], allocation.fresh);
assert.equal(allocation.via, allocation.leftText);
assert.equal(allocation.patched.note, 1);
assert.equal(allocation.changed, allocation.via);
assert.equal(allocation.kept(), 13);
assert.equal(allocation.extra(), 14);
assert.equal(allocation.shownText, allocation.leftText);
assert.equal(allocation.keptText, allocation.shownText);
assert.equal(allocation.sameText, allocation.shownText);
assert.equal(allocation.writtenText, allocation.shownText);
assert.equal(allocation.written.note, 2);
