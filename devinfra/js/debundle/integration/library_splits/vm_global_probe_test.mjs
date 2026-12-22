import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { createContext, runInContext } from "node:vm";
import { entryGraph, nativeSource } from "./entry_graph.mjs";

const tag = "typeof-undefined:optionalService";
const field = "global-property-undefined:optionalService";

// Only use fresh isolated contexts. A missing property does not rule out
// a lexical binding. Reject even a getter returning undefined before reading it.
function observe(context, previous, requireAbsent = true) {
  const root = runInContext("this", context);
  assert.ok(Reflect.getOwnPropertyDescriptor(root, "globalThis")?.value === root, "replaced global");
  assert.ok(runInContext("globalThis", context) === root, "shadowed global");
  if (requireAbsent) {
    assert.ok(!("optionalService" in root), "present property");
    assert.equal(runInContext("typeof optionalService", context), "undefined", "shadowed identifier");
  }
  const native = nativeSource(context, previous?.native);
  const getRoot = Reflect.apply(native.fn, undefined, ["return this"]);
  assert.ok(Reflect.apply(getRoot, undefined, []) === root);
  const deployment = { ...native.deployment, profile: "node-isolated-vm", codeGeneration: { strings: true } };
  return { native, deployment };
}

assert.equal(typeof global, "object");
assert.equal(runInContext("typeof global", createContext({})), "undefined");
for (const setup of [
  "globalThis.optionalService = undefined;",
  "Object.prototype.optionalService = 1;",
  'Object.defineProperty(globalThis, "optionalService", { get() { throw 1; } });',
  'Object.defineProperty(Object.prototype, "optionalService", { get() { throw 1; } });',
]) {
  const context = createContext({});
  runInContext(setup, context);
  assert.throws(() => observe(context), /present property/);
}
const replaced = createContext({});
runInContext("globalThis.globalThis = {};", replaced);
assert.throws(() => observe(replaced), /replaced global/);
const shadow = createContext({});
runInContext("let optionalService = 1;", shadow);
assert.throws(() => observe(shadow), /shadowed identifier/);

async function check(source, promises, expected, stop) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "vm-global-"));
  const file = path.join(root, "entry.mjs");
  const config = path.join(root, "vm.json");
  const moves = path.join(root, "move.json");
  const out = path.join(root, "out");
  writeFileSync(file, "const marker = 1; " + source);
  writeFileSync(
    moves,
    JSON.stringify([
      {
        source: "entry.mjs",
        target: "marker.mjs",
        units: [0],
        importOrder: [],
        imports: { "entry.mjs": ["marker.mjs"] },
      },
    ])
  );

  // Always recheck realm identities. A deliberate write in a rejection
  // fixture can invalidate absence. Endpoint samples alone miss temporary writes.
  const original = await entryGraph(file, {
    observe: (context, previous) => observe(context, previous, !previous || !stop),
  });
  const before = original.observations;
  assert.equal(original.api.result, expected);
  writeFileSync(config, JSON.stringify(before.deployment));
  const flags = ["ecmascript", "ecmascript-global", ...promises].flatMap((id) => ["--host-promise", id]);
  const args = ["--deployment", config, ...flags, file, moves, out];
  const run = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
  assert.ifError(run.error);
  const verdict = JSON.parse(run.stdout);
  assert.deepEqual(verdict.deployment, before.deployment);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.world, "deployment");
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
  const installed = await entryGraph(path.join(out, "entry.mjs"), { observe });
  assert.deepEqual(installed.observations.deployment, before.deployment);
  assert.equal(installed.api.result, expected);
}

const probe =
  'export const result = typeof optionalService === "undefined" && globalThis.optionalService === undefined;';
await check(probe, [field], true, { cause: "reference-world", reason: "typeof optionalService" });
await check(probe, [tag], true, {
  cause: "reference-world",
  reason: "unsupported host reference globalThis.optionalService",
  request: { kind: "property", receiver: "globalThis", key: "optionalService" },
});
await check(probe, [tag, field], true);
await check(
  'let result; try { result = optionalService; } catch { result = "missing"; } export { result };',
  [tag, field],
  "missing",
  {
    cause: "reference-world",
    reason: "unsupported host reference optionalService",
    request: { kind: "binding", name: "optionalService" },
  }
);
await check("globalThis.optionalService = 7; export const result = globalThis.optionalService;", [field], 7, {
  cause: "model",
  reason: "a property of host value globalThis is written",
});
await check(
  "Object.prototype.optionalService = 7; export const result = globalThis.optionalService; delete Object.prototype.optionalService;",
  [field],
  7,
  { cause: "promise-violated", reason: field }
);

// The reference fresh slot starts absent; the read occurs after installation.
// Moving the replacement ahead of the read changes which object is mutated.
const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "cached-read-"));
const input = path.join(dir, "entry.mjs");
const moves = path.join(dir, "moves.json");
const init = "const initial = globalThis.__record = { value: 1 };";
const cache = "const cached = globalThis.__record;";
const replace = "globalThis.__record = { value: 2 };";
const end = "cached.value += 10; export { initial, cached }; export const current = globalThis.__record;";
writeFileSync(input, [init, cache, replace, end].join("\n"));
const early = path.join(dir, "early.mjs");
writeFileSync(early, [init, replace, cache, end].join("\n"));

async function observeCache(file) {
  const { api } = await entryGraph(file);
  return {
    savedFirst: api.cached === api.initial,
    savedLast: api.cached === api.current,
    first: api.initial.value,
    last: api.current.value,
  };
}
const ordered = await observeCache(input);
assert.deepEqual(ordered, { savedFirst: true, savedLast: false, first: 11, last: 2 });
assert.deepEqual(await observeCache(early), { savedFirst: false, savedLast: true, first: 1, last: 12 });

for (const [name, units] of [
  ["ordered", [0, 1]],
  ["advanced", [0, 2]],
]) {
  writeFileSync(
    moves,
    JSON.stringify([
      { source: "entry.mjs", target: "part.mjs", units, importOrder: [], imports: { "entry.mjs": ["part.mjs"] } },
    ])
  );
  const out = path.join(dir, name);
  const args = ["--reference-fresh-global", "__record", input, moves, out];
  const run = spawnSync(process.env.OPERATIONS, args, { encoding: "utf8" });
  assert.ifError(run.error);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.mode, "certified-startup");
  if (name === "ordered") {
    assert.equal(run.status, 0, verdict.reason);
    assert.equal(verdict.status, "accepted");
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.equal(verdict.reference.end, "normal");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.equal(verdict.certificateStartup.world, "reference");
    assert.deepEqual(await observeCache(path.join(out, "entry.mjs")), ordered);
  } else {
    assert.equal(run.status, 1);
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.refusal.scheduleFailure.obligationCode, "structural_initializer_may_throw_ahead");
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  }
}
