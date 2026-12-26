import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { standardBuiltins } from "../../check_move.mjs";

const pristine = 'const seed = 7; function read() { return seed + "seed"; } export { read as value };';
const reference =
  'const initial = 7; function fetchValue() { return initial + "seed"; } export { fetchValue as value };';

function split(suffix = "") {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "presentation-"));
  const entry = path.join(root, "entry.mjs");
  const respelled = path.join(root, "respelled.mjs");
  const ops = path.join(root, "ops.json");
  const out = path.join(root, "out");
  const target = "reader.mjs";
  writeFileSync(entry, pristine + suffix);
  writeFileSync(respelled, reference);
  writeFileSync(
    ops,
    JSON.stringify([
      { source: "entry.mjs", target, units: [0, 1], importOrder: [], imports: { "entry.mjs": [target] } },
      { op: "rename", module: target, binding: "seed", to: "initial" },
      { op: "rename", module: target, binding: "read", to: "fetchValue" },
    ])
  );
  const flags = standardBuiltins;
  const run = spawnSync(process.env.DEBUNDLE, [...flags, entry, ops, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, suffix ? 1 : 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.mode, "certified-startup");
  return { entry, respelled, out, verdict };
}

async function observe(file) {
  const api = await import(file);
  assert.deepEqual(Object.keys(api), ["value"]);
  const text = Function.prototype.toString.call(api.value);
  const branch = api.value.name === "fetchValue" && text.includes("return initial") ? "final" : "original";
  return { text, name: api.value.name, result: api.value(), branch };
}

test("reflection follows the accepted spelling with the same public export", async () => {
  const { entry, respelled, out, verdict } = split();
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "reader.mjs"]);
  assert.deepEqual(await observe(entry), {
    text: 'function read() { return seed + "seed"; }',
    name: "read",
    result: "7seed",
    branch: "original",
  });
  const expected = await observe(respelled);
  assert.deepEqual(expected, {
    text: 'function fetchValue() { return initial + "seed"; }',
    name: "fetchValue",
    result: "7seed",
    branch: "final",
  });
  assert.deepEqual(await observe(path.join(out, "entry.mjs")), expected);
});

test("startup reflection still stops before publication", () => {
  const { out, verdict } = split(" Function.prototype.toString.call(read);");
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.reason, "unimplemented host function %Function.prototype.toString%");
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});
