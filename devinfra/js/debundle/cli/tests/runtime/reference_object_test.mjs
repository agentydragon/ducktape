import assert from "node:assert/strict";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { createContext, runInContext } from "node:vm";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runDebundle } from "../../check_move.mjs";
import { binding, specArgs, stageSpec } from "./selector_spec.mjs";

function check(selected, body, expected, stop, options = {}) {
  const { measured = true } = options;
  const host = Object.hasOwn(options, "host") ? options.host : { builtins: ["ecmascript"] };
  const realm = createContext({});
  const deployment = {
    version: 1,
    profile: "node_native_source",
    node: process.versions.node,
    callee: "%Function.prototype.toString%",
    receiver: "%Object.prototype.hasOwnProperty%",
    source: runInContext("Function.prototype.toString.call(Object.prototype.hasOwnProperty)", realm),
  };
  assert.equal(runInContext('"use strict"; ' + body + " result;", realm), expected);

  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "object-"));
  const profile = path.join(root, "profile.json");
  const spec = stageSpec(body + " export { result };", [binding(selected)], { owner: "part", host });
  const { out } = spec;
  writeFileSync(profile, JSON.stringify(deployment));
  const args = specArgs(spec, measured ? ["--deployment", profile] : []);
  const run = runDebundle(args);
  const verdict = JSON.parse(run.stdout);
  assert.deepEqual(verdict.deployment, measured ? deployment : undefined);
  const world = measured ? "deployment" : "reference";
  assert.equal(verdict.mode, "certified_startup");
  assert.ok(verdict.reference, verdict.reason);
  assert.equal(verdict.reference.world, world);
  assert.equal(verdict.guarantee, "all_outcomes");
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
  assert.equal(verdict.certificateStartup.world, world);
  // Replacing Object.is in the test runner would affect later assertions.
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), { output: "", exports: { result: expected } });
}

const missing = {
  cause: "reference_world",
  reason: "unsupported host reference Object",
  request: { kind: "binding", name: "Object" },
};

// Move the declaration itself. Only the local binding can answer this read in the default world.
const plain = { measured: false, host: undefined };
const compare = "const result = Object === 7;";
check("Object", "const Object = 7; " + compare, true, undefined, plain);
check("marker", "const marker = 7; " + compare, false, missing, plain);

// A native-source measurement alone does not supply a binding observation.
const read = "const result = Object.is(1, 1);";
const ambient = "const marker = 1; " + read;
check("marker", ambient, true, missing, { host: undefined });
check("marker", ambient, true);
check("Object", "const Object = { is(){return false;} }; " + read, false);
check("marker", "const marker = 1; let Object = 1; Object = 2; const result = Object;", 2);

check("marker", "const marker = 1; const old = Object; Object = {}; const result = old === Object;", false, {
  cause: "reference_world",
  reason: "opaque code",
});
check("marker", "const marker = 1; Object.is = function(){return false;}; " + read, false);
check("marker", "const marker = 1; const api = Object; api.is = () => false; " + read, false);
// The callee is saved before the argument replaces it. Only the next call sees the replacement.
check(
  "marker",
  "const marker = 1; const first = Object.is((Object.is = () => false, 1), 1); const result = first && !Object.is(1,1);",
  true
);
