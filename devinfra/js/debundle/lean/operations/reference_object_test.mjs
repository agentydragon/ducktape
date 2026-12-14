import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { createContext, runInContext } from "node:vm";

const stable = ["--host-promise", "ecmascript"];

async function check(source, expected, stop, flags = stable) {
  const realm = createContext({});
  const deployment = {
    version: 1,
    profile: "node-native-source",
    node: process.versions.node,
    callee: "%Function.prototype.toString%",
    receiver: "Object.prototype.hasOwnProperty",
    source: runInContext("Function.prototype.toString.call(Object.prototype.hasOwnProperty)", realm),
  };
  const body = "const marker = 1; " + source;
  assert.equal(runInContext('"use strict"; ' + body + " result;", realm), expected);

  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "object-"));
  const input = path.join(root, "entry.mjs");
  const moves = path.join(root, "moves.json");
  const profile = path.join(root, "profile.json");
  const out = path.join(root, "split");
  writeFileSync(input, body + " export { result };");
  writeFileSync(moves, JSON.stringify([{ source: "entry.mjs", target: "marker.mjs", units: [0] }]));
  writeFileSync(profile, JSON.stringify(deployment));
  const args = ["--deployment", profile, ...flags, input, moves, out];
  const run = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
  assert.ifError(run.error);
  const verdict = JSON.parse(run.stdout);
  assert.deepEqual(verdict.deployment, deployment);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.reference.world, "deployment");
  assert.equal(verdict.guarantee, "all-outcomes");
  if (stop) {
    assert.equal(run.status, 1);
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.reference.end, "stopped");
    assert.equal(verdict.reference.cause, stop.cause);
    assert.equal(verdict.reference.reason, stop.reason);
    assert.deepEqual(verdict.reference.unansweredHostRef, stop.request);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
    return;
  }
  assert.equal(run.status, 0, verdict.reason);
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.equal(verdict.certificateStartup.world, "deployment");
  const api = await import(pathToFileURL(path.join(out, "entry.mjs")));
  assert.equal(api.result, expected);
}

const read = "const result = Object.is(marker, 1);";
// The same measured native source does not answer an ambient binding.
await check(
  read,
  true,
  {
    cause: "reference-world",
    reason: "unsupported host reference Object",
    request: { kind: "binding", name: "Object" },
  },
  []
);
await check(read, true);
await check("const Object = { is(){return false;} }; " + read, false);
await check("let Object = 1; Object = 2; const result = Object;", 2);

await check("const old = Object; Object = {}; const result = old === Object;", false, {
  cause: "reference-world",
  reason: "opaque code",
});
const replacement = { cause: "model", reason: "an object is written to a property of host value %Object%" };
await check("Object.is = function(){return false;}; " + read, false, replacement);
await check("const api = Object; api.is = () => false; " + read, false, replacement);
// The callee is saved before the argument replaces it. Only the next call sees the replacement.
await check(
  "const first = Object.is((Object.is = () => false, 1), 1); const result = first && !Object.is(1,1);",
  true,
  replacement
);
