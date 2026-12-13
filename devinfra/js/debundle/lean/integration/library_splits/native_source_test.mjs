import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { entryGraph, nativeSource } from "./entry_graph.mjs";

const intrinsics = ["--host-promise", "ecmascript"];
const probe = `
  const inspect = Function.prototype.toString;
  export const result = inspect.call(Object.prototype.hasOwnProperty);
  if (result !== "function hasOwnProperty() { [native code] }") throw new Error("unexpected source");
`;

function input(source) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "node-source-"));
  const file = path.join(dir, "entry.mjs");
  writeFileSync(file, source);
  return file;
}

function move(file, deployment, expectedExit, promises = intrinsics) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "native-move-"));
  const out = path.join(dir, "out");
  const moves = path.join(dir, "moves.json");
  writeFileSync(moves, JSON.stringify([{ source: "entry.mjs", target: "inspect.mjs", units: [0] }]));
  const flags = [...promises];
  if (deployment) {
    const config = path.join(dir, "profile.json");
    writeFileSync(config, JSON.stringify(deployment));
    flags.push("--deployment", config);
  }
  const run = spawnSync(process.env.OPERATIONS, [...flags, file, moves, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.equal(run.status, expectedExit, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(existsSync(out), expectedExit === 0);
  if (expectedExit !== 0) {
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.certificateStartup, undefined);
  }
  return { verdict, entry: path.join(out, "entry.mjs") };
}

const file = input(probe);
const original = await entryGraph(file, { observe: nativeSource });
const { deployment } = original.observations;
const unsupported = "unimplemented host function %Function.prototype.toString%";

test("a verified intrinsic source can start the moved program only in the explicit realm", async () => {
  assert.equal(original.api.result, deployment.source);
  const open = move(file, undefined, 1);
  assert.equal(open.verdict.reference.reason, unsupported);
  const { entry, verdict } = move(file, deployment, 0);
  assert.deepEqual(verdict.deployment, deployment);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.world, "deployment");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const installed = await entryGraph(entry, { observe: nativeSource });
  assert.ok(installed.modules.has("inspect.mjs"));
  assert.deepEqual(installed.observations.deployment, deployment);
  assert.equal(installed.api.result, original.api.result);
});

test("profile mismatches fail before the reference run", () => {
  for (const mismatch of [
    { node: "0.0.0" },
    { callee: "Object.prototype.toString" },
    { receiver: "Object.prototype.valueOf" },
    { source: deployment.source + " " },
    { extra: true },
  ]) {
    const { verdict } = move(file, { ...deployment, ...mismatch }, 1);
    assert.match(verdict.reason, /exact pinned Node/);
    assert.equal(verdict.reference, undefined);
  }
  const { verdict } = move(file, deployment, 1, ["--host-promise", "window-startup"]);
  assert.match(verdict.reason, /conflicts with the window-startup promise/);
  assert.equal(verdict.reference, undefined);
});

test("the source observation alone supplies no bindings or string compilation", () => {
  const missing = move(file, deployment, 1, []);
  assert.deepEqual(missing.verdict.reference.unansweredHostRef, { kind: "binding", name: "Function" });
  const compile = input('const make = Function; make("return this")();');
  assert.equal(move(compile, deployment, 1).verdict.reference.reason, "unimplemented host function %Function%");
});

test("other builtins, program functions and extra arguments have no source observation", () => {
  for (const args of [
    "Object.prototype.valueOf",
    "function hasOwnProperty() {}",
    "Object.prototype.hasOwnProperty, 1",
  ]) {
    const source = input(`const inspect = Function.prototype.toString; export const result = inspect.call(${args});`);
    const { verdict } = move(source, deployment, 1);
    assert.equal(verdict.reference.reason, unsupported);
  }
});

test("startup uses the current method and receiver, including after replacement", async () => {
  const receiver = input(`
    const inspect = Function.prototype.toString;
    Object.prototype.hasOwnProperty = function hasOwnProperty() {};
    export const result = inspect.call(Object.prototype.hasOwnProperty);
  `);
  await assert.rejects(entryGraph(receiver, { observe: nativeSource }), /changed intrinsic hasOwnProperty/);
  assert.equal(move(receiver, deployment, 1).verdict.reference.reason, unsupported);
  const method = input(`
    const receiver = Object.prototype.hasOwnProperty;
    Function.prototype.toString = function () { throw 7; };
    Function.prototype.toString.call(receiver);
  `);
  await assert.rejects(entryGraph(method, { observe: nativeSource }), (value) => value === 7);
  assert.equal(move(method, deployment, 1).verdict.reference.end, "threw");
});

test("realm validation never invokes a new getter or replaced source method", async () => {
  const getter = input(`
    Object.defineProperty(Object.prototype, "hasOwnProperty", { get() { throw new Error("getter called"); } });
  `);
  await assert.rejects(entryGraph(getter, { observe: nativeSource }), /expected own data property hasOwnProperty/);
  const changed = input('Function.prototype.toString = function () { throw new Error("method called"); };');
  await assert.rejects(entryGraph(changed, { observe: nativeSource }), /changed intrinsic toString/);
});
