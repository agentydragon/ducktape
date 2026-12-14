import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { isArgumentsObject, isProxy } from "node:util/types";
import { createContext, runInContext } from "node:vm";
import { entryGraph, nativeSource, toStringCall, weakMapTag } from "./entry_graph.mjs";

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

// Run only in a fresh realm or with the original identities from that realm.
// Matching source text in a second realm cannot identify the Function constructor.
function observeNodeVm(context, previous) {
  const native = nativeSource(context, previous?.native);
  const global = runInContext("this", context);
  assert.ok(Reflect.getOwnPropertyDescriptor(global, "globalThis")?.value === global);
  const getGlobal = Reflect.apply(native.fn, undefined, ["return this"]);
  assert.ok(Reflect.apply(getGlobal, undefined, []) === global, "compiled function belongs to another realm");
  const deployment = { ...native.deployment, profile: "node-isolated-vm", codeGeneration: { strings: true } };
  return { native, deployment };
}

test("the same VM must supply both the native source and the compiled function's global", () => {
  const allowed = createContext({}, { codeGeneration: { strings: true } });
  const denied = createContext({}, { codeGeneration: { strings: false } });
  const observed = observeNodeVm(allowed);
  assert.equal(observed.deployment.source, deployment.source);
  assert.equal(nativeSource(denied).deployment.source, observed.deployment.source);
  assert.throws(() => observeNodeVm(denied), { name: "EvalError" });

  const other = createContext({});
  assert.deepEqual(observeNodeVm(other).deployment, observed.deployment);
  assert.throws(() => observeNodeVm(other, observed), /changed intrinsic Object/);
  other.Function = observed.native.fn;
  assert.throws(() => observeNodeVm(other), /belongs to another realm/);
  runInContext("Function.prototype.toString = function toString() { throw 7; }", allowed);
  assert.throws(() => observeNodeVm(allowed, observed), /changed intrinsic toString/);
});

const combined = input(`
  const compile = Function;
  const inspect = Function.prototype.toString;
  const getGlobal = compile("return this");
  const root = getGlobal();
  if (root !== globalThis || root.Function !== compile) throw 1;
  const empty = new compile("");
  export const result = inspect.call(root.Object.prototype.hasOwnProperty);
  if (result !== "function hasOwnProperty() { [native code] }" || getGlobal() !== root) throw 2;
  if (empty() !== undefined || empty === compile("")) throw 3;
`);
const measuredVm = await entryGraph(combined, { observe: observeNodeVm });

test("the standalone observations do not authorize the combined program", () => {
  const file = combined;
  assert.equal(measuredVm.api.result, measuredVm.observations.deployment.source);
  const isolated = ["--host-promise", "ecmascript-global"];
  const permit = "--reference-string-compilation";
  assert.equal(move(file, deployment, 1).verdict.reference.reason, "unimplemented host function %Function%");
  assert.equal(move(file, undefined, 1, [...intrinsics, ...isolated, permit]).verdict.reference.reason, unsupported);
  for (const flags of [
    [...intrinsics, ...isolated],
    [...intrinsics, ...isolated, permit],
    [permit, ...isolated, ...intrinsics],
  ]) {
    const { verdict } = move(file, deployment, 1, flags);
    assert.match(verdict.reason, /node-native-source.*ecmascript-global/);
    assert.equal(verdict.reference, undefined);
  }
});

const vmProfile = measuredVm.observations.deployment;
const vmFlags = [...intrinsics, "--host-promise", "ecmascript-global"];

test("one measured VM can call the saved compiled function before and after reading native source", async () => {
  const { entry, verdict } = move(combined, vmProfile, 0, vmFlags);
  assert.deepEqual(verdict.deployment, vmProfile);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.world, "deployment");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const installed = await entryGraph(entry, { observe: observeNodeVm });
  assert.ok(installed.modules.has("inspect.mjs"));
  assert.deepEqual(installed.observations.deployment, vmProfile);
  assert.equal(installed.api.result, measuredVm.api.result);
});

test("the isolated VM requires its own permission, exact source and both ambient premises", () => {
  for (const change of [
    { codeGeneration: undefined },
    { codeGeneration: { strings: false } },
    { codeGeneration: { strings: "true" } },
    { source: vmProfile.source + " " },
    { receiver: "%WeakMap%" },
    { extra: true },
  ]) {
    const { verdict } = move(combined, { ...vmProfile, ...change }, 1, vmFlags);
    assert.match(verdict.reason, /node-isolated-vm requires/);
    assert.equal(verdict.reference, undefined);
  }
  for (const flags of [
    intrinsics,
    ["--host-promise", "ecmascript-global"],
    [...vmFlags, "--reference-string-compilation"],
    [...vmFlags, "--browser-empty-import-map"],
  ]) {
    const { verdict } = move(combined, vmProfile, 1, flags);
    assert.match(verdict.reason, /node-isolated-vm/);
    assert.equal(verdict.reference, undefined);
  }
});

test("reference-only globals cannot augment a measured Node deployment", () => {
  for (const flags of [
    ["--reference-fresh-global", "__cache"],
    ["--reference-absent-global", "navigator"],
  ]) {
    const { verdict } = move(combined, vmProfile, 1, [...vmFlags, ...flags]);
    assert.match(verdict.reason, /global observations require an isolated reference world/);
    assert.equal(verdict.reference, undefined);
  }
});

test("Window compilation permission and Node source observations stay in their own realms", () => {
  const features = { stringCompilation: "allowed" };
  const windowProfile = { version: 1, profile: "window", features };
  const source = input(`
    const compile = Function;
    if (compile("return this")() !== window) throw 1;
    export const result = Function.prototype.toString.call(Object.prototype.hasOwnProperty);
  `);
  assert.equal(move(source, windowProfile, 1).verdict.reference.reason, unsupported);
  const { verdict } = move(combined, { ...vmProfile, codeGeneration: undefined, features }, 1, vmFlags);
  assert.match(verdict.reason, /node-isolated-vm requires/);
  assert.equal(verdict.reference, undefined);
  const conflict = move(combined, vmProfile, 1, [...vmFlags, "--host-promise", "window-startup"]);
  assert.match(conflict.verdict.reason, /window-startup/);
  assert.equal(conflict.verdict.reference, undefined);
});

test("the VM still declines unobserved source, open bodies and an unpromised global read", async () => {
  for (const [expression, reason] of [
    ['Function("return Object")()', "unimplemented host function %Function%"],
    ['Function("return this")().optionalService', "unsupported host reference globalThis.optionalService"],
    ['inspect.call(Function("return true"))', unsupported],
    ["inspect.call(function hasOwnProperty() {})", unsupported],
    ["inspect.call(WeakMap)", unsupported],
    ["inspect.call(Object.prototype.hasOwnProperty, 1)", unsupported],
  ]) {
    const file = input(`const inspect = Function.prototype.toString; export const value = ${expression};`);
    await entryGraph(file, { observe: observeNodeVm });
    assert.equal(move(file, vmProfile, 1, vmFlags).verdict.reference.reason, reason);
  }
});

test("restoring a receiver before the second VM observation cannot justify its replacement", async () => {
  const file = input(`
    const root = Function("return this")();
    const proto = root.Object.prototype;
    const saved = proto.hasOwnProperty;
    proto.hasOwnProperty = function hasOwnProperty() { return false; };
    const current = proto.hasOwnProperty;
    proto.hasOwnProperty = saved;
    export const result = Function.prototype.toString.call(current);
  `);
  const observed = await entryGraph(file, { observe: observeNodeVm });
  assert.deepEqual(observed.observations.deployment, vmProfile);
  assert.notEqual(observed.api.result, vmProfile.source);
  assert.equal(move(file, vmProfile, 1, vmFlags).verdict.reference.reason, unsupported);
});

test("matching endpoint observations cannot hide a temporary write through a global alias", async () => {
  const file = input(`
    const compile = Function;
    const alias = compile("return this")();
    alias.Function = function Function() { return () => false; };
    export const result = Function("return true")();
    alias.Function = compile;
  `);
  const observed = await entryGraph(file, { observe: observeNodeVm });
  assert.deepEqual(observed.observations.deployment, vmProfile);
  assert.equal(observed.api.result, false);
  const { reference } = move(file, vmProfile, 1, vmFlags).verdict;
  assert.match(reference.reason, /written to a property of host value globalThis/);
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

test("restoring the builtin cannot validate a temporary JavaScript receiver", async () => {
  const file = input(`
    const inspect = Function.prototype.toString;
    const saved = Object.prototype.hasOwnProperty;
    Object.prototype.hasOwnProperty = function hasOwnProperty() { return 17; };
    const current = Object.prototype.hasOwnProperty;
    Object.prototype.hasOwnProperty = saved;
    export const same = inspect.call(current) === inspect.call(saved);
  `);
  const observed = await entryGraph(file, { observe: nativeSource });
  assert.equal(observed.api.same, false);
  assert.deepEqual(observed.observations.deployment, deployment);
  assert.equal(move(file, deployment, 1).verdict.reference.reason, unsupported);
});

test("realm validation never invokes a new getter or replaced source method", async () => {
  const getter = input(`
    Object.defineProperty(Object.prototype, "hasOwnProperty", { get() { throw new Error("getter called"); } });
  `);
  await assert.rejects(entryGraph(getter, { observe: nativeSource }), /expected own data property hasOwnProperty/);
  const changed = input('Function.prototype.toString = function () { throw new Error("method called"); };');
  await assert.rejects(entryGraph(changed, { observe: nativeSource }), /changed intrinsic toString/);
});

const tagSource = `
  const ctor = WeakMap;
  export const result = Symbol.toStringTag in Object(ctor);
  if (result) throw 1;
`;
const tagFile = input(tagSource);
const observed = await entryGraph(tagFile, { observe: weakMapTag });
const tagged = observed.observations.deployment;
const missingTag = "a symbol property of host value %WeakMap%";

test("the measured constructor chain answers presence without authorizing a symbol read", async () => {
  assert.equal(observed.api.result, false);
  assert.equal(
    Object.getOwnPropertyDescriptor(observed.observations.ctor.prototype, Symbol.toStringTag).value,
    "WeakMap"
  );
  for (const profile of [undefined, deployment]) {
    assert.equal(move(tagFile, profile, 1).verdict.reference.reason, missingTag);
  }
  const { entry, verdict } = move(tagFile, tagged, 0);
  assert.deepEqual(verdict.deployment, tagged);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const installed = await entryGraph(entry, { observe: weakMapTag });
  assert.ok(installed.modules.has("inspect.mjs"));
  assert.deepEqual(installed.observations.deployment, tagged);
  assert.equal(installed.api.result, observed.api.result);
  for (const [expression, expected, reason] of [
    ["ctor[Symbol.toStringTag]", undefined, missingTag],
    ["Symbol.iterator in ctor", false, missingTag],
    ['Symbol("Symbol.toStringTag") in ctor', false, missingTag],
    ['Symbol.for("Symbol.toStringTag") in ctor', false, missingTag],
    ["Symbol.toStringTag in Map", false, "a symbol property of host value %Map%"],
  ]) {
    const file = input(`const ctor = WeakMap; export const result = ${expression};`);
    assert.equal((await entryGraph(file)).api.result, expected);
    assert.equal(move(file, tagged, 1).verdict.reference.reason, reason);
  }
});

test("tag presence follows live prototype descriptors without calling an inherited getter", async () => {
  for (const owner of ["Function.prototype", "Object.prototype"]) {
    const file = input(`
      const ctor = WeakMap;
      const key = Symbol.toStringTag;
      if (key in ctor) throw 1;
      Object.defineProperties(${owner}, { [key]: { configurable: true, get() { throw 2; } } });
      const present = key in ctor;
      delete ${owner}[key];
      if (!present || key in ctor) throw 3;
      export { present };
    `);
    const before = await entryGraph(file, { observe: weakMapTag });
    assert.equal(before.api.present, true);
    const { entry, verdict } = move(file, tagged, 0);
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.equal((await entryGraph(entry, { observe: weakMapTag })).api.present, before.api.present);
  }
});

test("a changed prototype link cannot reuse the observed negative answer", async () => {
  const file = input(`
    const ctor = WeakMap;
    Object.setPrototypeOf(Function.prototype, { get [Symbol.toStringTag]() { throw 1; } });
    export const present = Symbol.toStringTag in ctor;
  `);
  assert.equal((await entryGraph(file)).api.present, true);
  await assert.rejects(entryGraph(file, { observe: weakMapTag }), /changed prototype chain/);
  assert.equal(move(file, tagged, 1).verdict.reference.reason, missingTag);
  for (const setup of [
    "Object.setPrototypeOf(WeakMap, null);",
    "Object.defineProperties(WeakMap, { [Symbol.toStringTag]: { get() { throw 1; } } });",
  ]) {
    const changed = input(`const ctor = WeakMap; ${setup} export const present = Symbol.toStringTag in ctor;`);
    await assert.rejects(
      entryGraph(changed, { observe: weakMapTag }),
      /changed prototype chain|unexpected tag descriptor/
    );
    assert.equal(move(changed, tagged, 1).verdict.reference.reason, "host value %WeakMap% is inspected");
  }
  for (const setup of [
    "Object.defineProperty(Object.prototype, Symbol.toStringTag, { get() { throw 1; } });",
    "globalThis.WeakMap = function WeakMap() {};",
  ]) {
    await assert.rejects(
      entryGraph(input(setup), { observe: weakMapTag }),
      /unexpected tag descriptor|changed WeakMap/
    );
  }
});

test("a tag observation must identify the exact key, constructor and parent", () => {
  for (const change of [
    { receiver: "%Map%" },
    { key: "Symbol.iterator" },
    { prototype: "%WeakMap.prototype%" },
    { own: true },
  ]) {
    const profile = { ...tagged, tagLookup: { ...tagged.tagLookup, ...change } };
    const { verdict } = move(tagFile, profile, 1);
    assert.equal(verdict.reference, undefined);
    assert.match(verdict.reason, /exact pinned Node/);
  }
});

// Supply the descriptor in the fresh realm before loading the entry. Inspect
// only presence, never [[Get]], and recheck the receiver and links on exit.
function observeDefineProperty(ownDescriptor) {
  return (context, previous) => {
    const native = nativeSource(context, previous?.native);
    const fn = Reflect.getOwnPropertyDescriptor(native.object, "defineProperty")?.value;
    assert.ok(typeof fn === "function" && (!previous || fn === previous.fn), "changed defineProperty");
    const key = Symbol.toStringTag;
    if (!previous && ownDescriptor) Object.defineProperty(fn, key, ownDescriptor);
    const own = Reflect.getOwnPropertyDescriptor(fn, key) !== undefined;
    assert.equal(own, Boolean(ownDescriptor), "changed own tag presence");
    assert.ok(
      Reflect.getPrototypeOf(fn) === native.functionProto &&
        Reflect.getPrototypeOf(native.functionProto) === native.objectProto &&
        Reflect.getPrototypeOf(native.objectProto) === null,
      "changed callable prototype chain"
    );
    const definePropertyTag = {
      receiver: "%Object.defineProperty%",
      key: "Symbol.toStringTag",
      prototype: "%Function.prototype%",
      own,
    };
    return { native, fn, deployment: { ...native.deployment, definePropertyTag } };
  };
}

function methodTagInput(expected) {
  return input(`
    const fn = Object(Object.defineProperty);
    export const present = Symbol.toStringTag in fn;
    if (present !== ${expected}) throw 1;
  `);
}
const missingMethodTag = "a symbol property of host value %Object.defineProperty%";

async function checkMethodTag(file, expected, ownDescriptor) {
  const observe = observeDefineProperty(ownDescriptor);
  const original = await entryGraph(file, { observe });
  assert.equal(original.api.present, expected);
  const profile = original.observations.deployment;
  const { entry, verdict } = move(file, profile, 0);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.deployment, profile);
  const installed = await entryGraph(entry, { observe });
  assert.ok(installed.modules.has("inspect.mjs"));
  assert.deepEqual(installed.observations.deployment, profile);
  assert.equal(installed.api.present, expected);
  return profile;
}

test("an own tag counts even when undefined or a throwing accessor, without authorizing Get", async () => {
  const read = input("const fn = Object.defineProperty; export const value = fn[Symbol.toStringTag];");
  for (const descriptor of [
    undefined,
    { value: undefined },
    {
      get() {
        throw 17;
      },
    },
  ]) {
    const profile = await checkMethodTag(methodTagInput(!!descriptor), !!descriptor, descriptor);
    const actual = entryGraph(read, { observe: observeDefineProperty(descriptor) });
    if (descriptor?.get) await assert.rejects(actual, (error) => error === 17);
    else assert.equal((await actual).api.value, undefined);
    assert.equal(move(read, profile, 1).verdict.reference.reason, missingMethodTag);
  }
});

test("a converted method tracks live inherited tag descriptors through deletion", async () => {
  for (const owner of ["Function.prototype", "Object.prototype"]) {
    const file = input(`
      const fn = Object(Object.defineProperty);
      const key = Symbol.toStringTag;
      if (key in fn) throw 1;
      Object.defineProperties(${owner}, { [key]: { configurable: true, value: undefined } });
      if (!(key in fn)) throw 2;
      Object.defineProperties(${owner}, { [key]: { configurable: true, get() { throw 3; } } });
      export const present = key in fn;
      delete ${owner}[key];
      if (!present || key in fn) throw 4;
    `);
    await checkMethodTag(file, true);
  }
});

test("method tag presence requires the exact receiver, symbol and observed chain", async () => {
  const observe = observeDefineProperty();
  const methodTag = methodTagInput(false);
  const profile = (await entryGraph(methodTag, { observe })).observations.deployment;
  for (const other of [undefined, deployment, tagged]) {
    assert.equal(move(methodTag, other, 1).verdict.reference.reason, missingMethodTag);
  }
  assert.equal(move(tagFile, profile, 1).verdict.reference.reason, missingTag);
  // A deployment supplying the opposite own-presence fact cannot pass
  // the program's startup assertion, even on an otherwise empty chain.
  const opposite = { ...profile, definePropertyTag: { ...profile.definePropertyTag, own: true } };
  assert.equal(move(methodTag, opposite, 1).verdict.reference.end, "threw");
  for (const change of [
    { receiver: "%Object.defineProperties%" },
    { key: "Symbol.iterator" },
    { prototype: "%Object.prototype%" },
    { own: "false" },
  ]) {
    const invalid = { ...profile, definePropertyTag: { ...profile.definePropertyTag, ...change } };
    const { verdict } = move(methodTag, invalid, 1);
    assert.equal(verdict.reference, undefined);
    assert.match(verdict.reason, /exact pinned Node/);
  }
  for (const key of ["Symbol.iterator", 'Symbol("Symbol.toStringTag")']) {
    const file = input(`const fn = Object.defineProperty; export const present = ${key} in fn;`);
    assert.equal((await entryGraph(file, { observe })).api.present, false);
    assert.equal(move(file, profile, 1).verdict.reference.reason, missingMethodTag);
  }
  for (const [setup, reason] of [
    ["Object.setPrototypeOf(Function.prototype, { get [Symbol.toStringTag]() { throw 1; } });", missingMethodTag],
    ["Object.setPrototypeOf(fn, null);", "host value %Object.defineProperty% is inspected"],
    [
      "Object.defineProperties(fn, { [Symbol.toStringTag]: { value: undefined } });",
      "host value %Object.defineProperty% is inspected",
    ],
  ]) {
    const file = input(`const fn = Object.defineProperty; ${setup} export const present = Symbol.toStringTag in fn;`);
    await assert.rejects(entryGraph(file, { observe }), /changed callable prototype chain|changed own tag presence/);
    assert.equal(move(file, profile, 1).verdict.reference.reason, reason);
  }
});

const callFile = input(`
  const inspect = Object.prototype.toString;
  export const result = inspect.call === Function.prototype.call;
  if (!result) throw 1;
`);
const measured = await entryGraph(callFile, { observe: toStringCall });
const withCall = measured.observations.deployment;
const callOnly = { ...deployment, inheritedCall: withCall.inheritedCall };

test("only the measured method inherits the verified call identity", async () => {
  assert.equal(measured.api.result, true);
  for (const profile of [undefined, deployment, tagged]) {
    assert.deepEqual(move(callFile, profile, 1).verdict.reference.unansweredHostRef, {
      kind: "property",
      receiver: "Object.prototype.toString",
      key: "call",
    });
  }
  for (const profile of [callOnly, withCall]) {
    const { entry, verdict } = move(callFile, profile, 0);
    assert.deepEqual(verdict.deployment, profile);
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    const installed = await entryGraph(entry, { observe: toStringCall });
    assert.ok(installed.modules.has("inspect.mjs"));
    assert.equal(installed.api.result, true);
    assert.deepEqual(installed.observations.deployment, withCall);
  }
  assert.equal(move(tagFile, callOnly, 1).verdict.reference.reason, missingTag);
  for (const [method, key] of [
    ["valueOf", "call"],
    ["toString", "apply"],
  ]) {
    const file = input(`const inspect = Object.prototype.${method}; export const method = inspect.${key};`);
    assert.deepEqual(move(file, withCall, 1).verdict.reference.unansweredHostRef, {
      kind: "property",
      receiver: `Object.prototype.${method}`,
      key,
    });
  }
});

test("the measured property does not answer the call on WeakMap", async () => {
  const file = input("const inspect = Object.prototype.toString; export const result = inspect.call(WeakMap);");
  assert.equal((await entryGraph(file, { observe: toStringCall })).api.result, "[object Function]");
  assert.equal(
    move(file, withCall, 1).verdict.reference.reason,
    "unimplemented host function Object.prototype.toString"
  );
});

test("a live getter, replacement or deletion invalidates the observed call method", async () => {
  for (const [setup, expected] of [
    ["Function.prototype.call = function call() {};", false],
    ["delete Function.prototype.call;", false],
    ['Object.defineProperty(Function.prototype, "call", { get() { return original; } });', true],
  ]) {
    const file = input(`
      const inspect = Object.prototype.toString;
      const original = Function.prototype.call;
      ${setup}
      export const result = inspect.call === original;
    `);
    assert.equal((await entryGraph(file)).api.result, expected);
    await assert.rejects(
      entryGraph(file, { observe: toStringCall }),
      /changed Function.prototype.call|expected data methods/
    );
    const { reference } = move(file, withCall, 1).verdict;
    assert.equal(
      reference.reason,
      "cannot verify Object.prototype.toString.call after Function.prototype.call changed"
    );
  }
});

test("mutating the host method itself stops before a stale inherited lookup", async () => {
  for (const [setup, refusal] of [
    ["Object.setPrototypeOf(inspect, null);", /changed method prototype/],
    ['Object.defineProperty(inspect, "call", { get() { return Function.prototype.call; } });', /own call property/],
  ]) {
    const file = input(`const inspect = Object.prototype.toString; ${setup} export const method = inspect.call;`);
    await assert.rejects(entryGraph(file, { observe: toStringCall }), refusal);
    const { reference } = move(file, withCall, 1).verdict;
    assert.equal(reference.reason, "host value Object.prototype.toString is inspected");
    assert.equal(reference.ordinal, 1);
  }
});

test("the observer rejects a changed method or inheritance link without invoking getters", async () => {
  for (const [setup, refusal] of [
    ["Object.prototype.toString = function toString() {};", /changed Object.prototype.toString/],
    ['Object.defineProperty(Object.prototype.toString, "call", { get() { throw 1; } });', /own call property/],
    ['Object.defineProperty(Function.prototype, "call", { get() { throw 1; } });', /expected data methods/],
    ['Object.defineProperty(Object.prototype, "toString", { get() { throw 1; } });', /expected data methods/],
  ]) {
    await assert.rejects(entryGraph(input(setup), { observe: toStringCall }), refusal);
  }
});

test("only the exact inherited call observation is accepted", () => {
  for (const change of [
    { receiver: "Object.prototype.valueOf" },
    { key: "apply" },
    { value: "Function.prototype.apply" },
    { prototype: "%Object.prototype%" },
    { own: true },
  ]) {
    const profile = { ...withCall, inheritedCall: { ...withCall.inheritedCall, ...change } };
    const { verdict } = move(callFile, profile, 1);
    assert.equal(verdict.reference, undefined);
    assert.match(verdict.reason, /exact pinned Node/);
  }
});

// Validate the data methods and the tag-free chain before calling either
// intrinsic. Repeat in the same realm after the module has run.
function observeBuiltin(context, previous) {
  const methods = toStringCall(context, previous?.methods);
  const { ctor } = methods.tag;
  assert.equal(Reflect.get(ctor, Symbol.toStringTag), undefined);
  const weakMapToString = {
    callee: "Object.prototype.toString",
    receiver: "%WeakMap%",
    arguments: [],
    result: Reflect.apply(methods.method, ctor, []),
  };
  return { methods, deployment: { ...methods.deployment, weakMapToString } };
}

const builtinFile = input(`
  const inspect = Object.prototype.toString;
  export const result = inspect.call(WeakMap);
  if (result !== "[object Function]") throw 1;
`);
const baseline = await entryGraph(builtinFile, { observe: observeBuiltin });
const withBuiltin = baseline.observations.deployment;

test("the measured zero-argument call survives a move and reads the live chain each time", async () => {
  assert.equal(baseline.api.result, "[object Function]");
  const restored = input(`
    const inspect = Object.prototype.toString;
    const key = Symbol.toStringTag;
    Object.defineProperties(Function.prototype, { [key]: { configurable: true, get() { throw 2; } } });
    if (!(key in WeakMap)) throw 3;
    delete Function.prototype[key];
    export const result = inspect.call(WeakMap);
    if (result !== "[object Function]") throw 4;
  `);
  for (const file of [builtinFile, restored]) {
    const original = await entryGraph(file, { observe: observeBuiltin });
    const { entry, verdict } = move(file, withBuiltin, 0);
    assert.deepEqual(verdict.deployment, withBuiltin);
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    const installed = await entryGraph(entry, { observe: observeBuiltin });
    assert.ok(installed.modules.has("inspect.mjs"));
    assert.deepEqual(installed.observations.deployment, withBuiltin);
    assert.equal(installed.api.result, original.api.result);
  }
});

test("the builtin observation is scoped to an exact invocation and requires the constructor link", () => {
  for (const change of [
    { callee: "%Function.prototype.toString%" },
    { receiver: "%Map%" },
    { arguments: [0] },
    { result: "[object WeakMap]" },
  ]) {
    const profile = { ...withBuiltin, weakMapToString: { ...withBuiltin.weakMapToString, ...change } };
    const { verdict } = move(builtinFile, profile, 1);
    assert.equal(verdict.reference, undefined);
    assert.match(verdict.reason, /exact pinned Node/);
  }
  const missing = { ...callOnly, weakMapToString: withBuiltin.weakMapToString };
  assert.match(move(builtinFile, missing, 1).verdict.reason, /requires.*tagLookup/);
  const noMethod = { ...tagged, weakMapToString: withBuiltin.weakMapToString };
  assert.deepEqual(move(builtinFile, noMethod, 1).verdict.reference.unansweredHostRef, {
    kind: "property",
    receiver: "Object.prototype.toString",
    key: "call",
  });
});

test("replacing the method with a same-named function still runs its body", async () => {
  const file = input(`
    const ctor = WeakMap;
    Object.prototype.toString = function toString() { throw 17; };
    Object.prototype.toString.call(ctor);
  `);
  await assert.rejects(entryGraph(file), (value) => value === 17);
  assert.equal(move(file, withBuiltin, 1).verdict.reference.end, "threw");
});

const unsupportedTagCall = "unimplemented host function Object.prototype.toString";

test("matching the prototype and every own descriptor does not copy the arguments brand", async () => {
  const file = input(`
    const inspect = Object.prototype.toString;
    function capture() { return arguments; }
    const original = capture();
    const copy = Object.create(Object.getPrototypeOf(original));
    Object.defineProperties(copy, Object.getOwnPropertyDescriptors(original));
    export const genuine = inspect.call(original);
    export const imitation = inspect.call(copy);
  `);
  const { api } = await entryGraph(file, { observe: toStringCall });
  assert.equal(api.genuine, "[object Arguments]");
  assert.equal(api.imitation, "[object Object]");
  // Reinstalling the strict callee's host accessors requires a separate capability.
  assert.equal(move(file, callOnly, 1).verdict.reference.reason, "host value %ThrowTypeError% is inspected");
});

test("the verified call method supplies no tag for an unbranded receiver", async () => {
  for (const [receiver, expected] of [
    ["Object.create(original)", "[object Object]"],
    ["new Proxy(original, {})", "[object Object]"],
    ["Math", "[object Math]"],
  ]) {
    const file = input(`
      const inspect = Object.prototype.toString;
      function capture() { return arguments; }
      const original = capture();
      export const result = inspect.call(${receiver});
    `);
    assert.equal((await entryGraph(file, { observe: toStringCall })).api.result, expected);
    assert.equal(move(file, callOnly, 1).verdict.reference.reason, unsupportedTagCall);
  }
});

test("a saved method observes the original arguments through an Object alias", async () => {
  const file = input(`
    const inspect = Object.prototype.toString;
    function capture() { return arguments; }
    const original = capture();
    const alias = Object(original);
    export const result = inspect.call(alias);
    if (result !== "[object Arguments]" || alias !== original) throw 1;
  `);
  const { api } = await entryGraph(file, { observe: toStringCall });
  assert.equal(api.result, "[object Arguments]");
  assert.equal(move(file, undefined, 1).verdict.reference.unansweredHostRef.key, "call");
  const { entry, verdict } = move(file, callOnly, 0);
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const installed = await entryGraph(entry, { observe: toStringCall });
  assert.ok(installed.modules.has("inspect.mjs"));
  assert.equal(installed.api.result, api.result);
});

test("a saved arguments tag method survives replacement and a changed prototype", async () => {
  const file = input(`
    const inspect = Object.prototype.toString;
    function capture() { return arguments; }
    const original = capture(1);
    const alias = Object(original);
    Object.setPrototypeOf(alias, null);
    alias.toString = function toString() { return "replacement"; };
    if (alias.toString() !== "replacement") throw 1;
    export const result = inspect.call(alias);
    if (result !== "[object Arguments]") throw 2;
  `);
  const { api } = await entryGraph(file, { observe: toStringCall });
  assert.equal(api.result, "[object Arguments]");
  const { entry, verdict } = move(file, callOnly, 0);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.equal((await entryGraph(entry, { observe: toStringCall })).api.result, api.result);
});

test("a tag getter can abort the saved call before publication", async () => {
  const file = input(`
    const inspect = Object.prototype.toString;
    function capture() { return arguments; }
    const value = capture();
    Object.defineProperty(value, Symbol.toStringTag, { get() { throw 37; } });
    inspect.call(value);
  `);
  await assert.rejects(entryGraph(file), (error) => error === 37);
  assert.equal(move(file, callOnly, 1).verdict.reference.end, "threw");
});

test("method tag absence and a constructor's builtin result do not authorize the method call", async () => {
  const file = input(`
    const fn = Object(Object.defineProperty);
    if (Symbol.toStringTag in fn) throw 1;
    export const result = Object.prototype.toString.call(fn);
  `);
  const method = observeDefineProperty();
  const { api, observations } = await entryGraph(file, {
    observe: (context, previous) => ({
      method: method(context, previous?.method),
      builtin: observeBuiltin(context, previous?.builtin),
    }),
  });
  assert.equal(api.result, "[object Function]");
  const profile = { ...observations.builtin.deployment, ...observations.method.deployment };
  assert.equal(move(file, profile, 1).verdict.reference.reason, unsupportedTagCall);
});

// Object.prototype.toString checks IsArray and the arguments exotic case
// before IsCallable. Observe those facts without consulting the result.
function observeMethodCall(ownDescriptor) {
  const observeMethod = observeDefineProperty(ownDescriptor);
  return (context, previous) => {
    const method = observeMethod(context, previous?.method);
    const methods = toStringCall(context, previous?.methods);
    const { fn } = method;
    const ordinaryCallable = typeof fn === "function" && !isProxy(fn) && !Array.isArray(fn) && !isArgumentsObject(fn);
    assert.equal(ordinaryCallable, true);
    const deployment = {
      ...method.deployment,
      inheritedCall: methods.deployment.inheritedCall,
      definePropertyTag: { ...method.deployment.definePropertyTag, ordinaryCallable },
    };
    return { method, methods, deployment };
  };
}

test("a converted intrinsic method uses its own callable classification and the live tag chain", async () => {
  const observe = observeMethodCall();
  for (const setup of [
    "",
    `Object.defineProperties(Function.prototype, { [key]: { configurable: true, get() { throw 2; } } });
     if (!(key in fn)) throw 3;
     delete Function.prototype[key];`,
  ]) {
    const file = input(`
      const fn = Object(Object.defineProperty);
      const key = Symbol.toStringTag;
      ${setup}
      if (key in fn) throw 4;
      export const result = Object.prototype.toString.call(fn);
      if (result !== "[object Function]") throw 5;
    `);
    const original = await entryGraph(file, { observe });
    assert.equal(original.api.result, "[object Function]");
    const profile = original.observations.deployment;
    const { entry, verdict } = move(file, profile, 0);
    assert.equal(verdict.mode, "certified-startup");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.deepEqual(verdict.deployment, profile);
    const installed = await entryGraph(entry, { observe });
    assert.ok(installed.modules.has("inspect.mjs"));
    assert.deepEqual(installed.observations.deployment, profile);
    assert.equal(installed.api.result, original.api.result);
  }
});

test("a method classification cannot skip an own or inherited descriptor", async () => {
  const file = input("const fn = Object.defineProperty; export const result = Object.prototype.toString.call(fn);");
  const own = await entryGraph(file, { observe: observeMethodCall({ value: "Own" }) });
  assert.equal(own.api.result, "[object Own]");
  assert.equal(move(file, own.observations.deployment, 1).verdict.reference.reason, unsupportedTagCall);
  const observe = observeMethodCall();
  const { observations } = await entryGraph(file, { observe });
  for (const [owner, descriptor, expected] of [
    ["Function.prototype", 'value: "Inherited"', "[object Inherited]"],
    ["Object.prototype", "get() { if (this === fn) throw 37; }", 37],
  ]) {
    const changed = input(`
      const fn = Object.defineProperty;
      const key = Symbol.toStringTag;
      if (key in fn) throw 1;
      Object.defineProperties(${owner}, { [key]: { configurable: true, ${descriptor} } });
      export const result = Object.prototype.toString.call(fn);
      delete ${owner}[key];
    `);
    if (expected === 37) await assert.rejects(entryGraph(changed, { observe }), (error) => error === 37);
    else assert.equal((await entryGraph(changed, { observe })).api.result, expected);
    assert.equal(move(changed, observations.deployment, 1).verdict.reference.reason, unsupportedTagCall);
  }
});

test("callable evidence is receiver-specific and gives no direct symbol read", async () => {
  const observe = observeMethodCall();
  for (const args of ["WeakMap", "function defineProperty() {}", "Object.defineProperty, 0"]) {
    const file = input(`const inspect = Object.prototype.toString; export const result = inspect.call(${args});`);
    const { api, observations } = await entryGraph(file, { observe });
    assert.equal(api.result, "[object Function]");
    // Even with a separate negative tag lookup on WeakMap, the method's
    // structural observation cannot supply the constructor's builtin tag.
    const profile = { ...observations.deployment, tagLookup: observations.methods.deployment.tagLookup };
    assert.equal(move(file, profile, 1).verdict.reference.reason, unsupportedTagCall);
  }
  const file = input("const fn = Object.defineProperty; export const tag = fn[Symbol.toStringTag];");
  const { api, observations } = await entryGraph(file, { observe });
  assert.equal(api.tag, undefined);
  const profile = observations.deployment;
  assert.equal(move(file, profile, 1).verdict.reference.reason, missingMethodTag);
  const invalid = { ...profile, definePropertyTag: { ...profile.definePropertyTag, ordinaryCallable: "true" } };
  const { verdict } = move(file, invalid, 1);
  assert.equal(verdict.reference, undefined);
  assert.match(verdict.reason, /exact pinned Node/);
});

// The same getter observes a different receiver when read from a prototype.
// A presence check does not run it. Returning undefined still has effects.
function accessorCase(owner, expression) {
  return input(`
    const inspect = Object.prototype.toString;
    const key = Symbol.toStringTag;
    let reads = 0;
    let receiver;
    Object.defineProperties(${owner}, { [key]: { configurable: true, get() {
      reads++;
      receiver = this;
      return undefined;
    } } });
    if (!(key in WeakMap) || reads !== 0) throw 1;
    export const result = ${expression};
    if (reads !== 1) throw 2;
    delete ${owner}[key];
    export const onConstructor = receiver === WeakMap;
    export { reads };
  `);
}

test("presence, a prototype read, direct access and the builtin's Get have distinct effects", async () => {
  for (const owner of ["Function.prototype", "Object.prototype"]) {
    for (const [expression, expected, onConstructor, stop] of [
      ["Function.prototype[key]", undefined, false, null],
      ["WeakMap[key]", undefined, true, missingTag],
      ["inspect.call(WeakMap)", "[object Function]", true, unsupportedTagCall],
    ]) {
      const file = accessorCase(owner, expression);
      const { api } = await entryGraph(file, { observe: observeBuiltin });
      assert.deepEqual([api.result, api.onConstructor, api.reads], [expected, onConstructor, 1]);
      if (stop) {
        assert.equal(move(file, withBuiltin, 1).verdict.reference.reason, stop);
      } else {
        const { entry, verdict } = move(file, withBuiltin, 0);
        assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
        const installed = await entryGraph(entry, { observe: observeBuiltin });
        assert.deepEqual({ ...installed.api }, { ...api });
      }
    }
  }
});

test("the zero-argument builtin reads a live tag and propagates an inherited throw", async () => {
  for (const [descriptor, expected] of [
    ['value: "Custom"', "[object Custom]"],
    ['get() { return this === WeakMap ? "Constructor" : "Other"; }', "[object Constructor]"],
    ["get() { throw 42; }", 42],
  ]) {
    const file = input(`
      const inspect = Object.prototype.toString;
      const key = Symbol.toStringTag;
      if (key in WeakMap) throw 1;
      Object.defineProperties(Function.prototype, { [key]: { configurable: true, ${descriptor} } });
      export const result = inspect.call(WeakMap);
      delete Function.prototype[key];
    `);
    if (expected === 42) await assert.rejects(entryGraph(file), (error) => error === 42);
    else assert.equal((await entryGraph(file, { observe: observeBuiltin })).api.result, expected);
    assert.equal(move(file, withBuiltin, 1).verdict.reference.reason, unsupportedTagCall);
  }
});

test("matching native results for another receiver or an extra argument give no call evidence", async () => {
  for (const args of ["Map", "function WeakMap() {}", "WeakMap, 0"]) {
    const file = input(`const inspect = Object.prototype.toString; export const result = inspect.call(${args});`);
    assert.equal((await entryGraph(file, { observe: observeBuiltin })).api.result, "[object Function]");
    assert.equal(move(file, withBuiltin, 1).verdict.reference.reason, unsupportedTagCall);
  }
});

test("a changed chain or an instance cannot use the constructor's builtin tag", async () => {
  const changed = input(`
    const inspect = Object.prototype.toString;
    Object.setPrototypeOf(Function.prototype, { [Symbol.toStringTag]: "Other" });
    export const result = inspect.call(WeakMap);
  `);
  const instance = input(
    "const inspect = Object.prototype.toString; export const result = inspect.call(new WeakMap());"
  );
  for (const [file, expected] of [
    [changed, "[object Other]"],
    [instance, "[object WeakMap]"],
  ]) {
    assert.equal((await entryGraph(file)).api.result, expected);
    assert.equal(move(file, withBuiltin, 1).verdict.reference.reason, unsupportedTagCall);
  }
});

const constructorSource = input(`
  const inspect = Function.prototype.toString;
  export const result = inspect.call(WeakMap);
  if (result !== "function WeakMap() { [native code] }") throw 1;
`);

test("neither another builtin's source nor the Function tag identifies the constructor source", async () => {
  const original = await entryGraph(constructorSource, { observe: observeBuiltin });
  const { tag } = original.observations.methods;
  const measured = Reflect.apply(tag.native.method, tag.ctor, []);
  assert.equal(original.api.result, measured);
  assert.notEqual(measured, deployment.source);
  for (const profile of [deployment, withBuiltin]) {
    assert.equal(move(constructorSource, profile, 1).verdict.reference.reason, unsupported);
  }
});

// The caller has already checked the original receiver's own data
// descriptor. Apply the source method from that same fresh realm.
function measuredSource(native, receiver, fn) {
  assert.ok(Reflect.getPrototypeOf(fn) === native.functionProto, "foreign source receiver");
  return { callee: native.deployment.callee, receiver, arguments: [], source: Reflect.apply(native.method, fn, []) };
}

// Revalidate the constructor and source method before each observation.
// Only pass the two native source records to Operations.
function observeSources(context, previous) {
  const tag = weakMapTag(context, previous?.tag);
  const { native, ctor } = tag;
  const weakMapSource = measuredSource(native, "%WeakMap%", ctor);
  return { tag, deployment: { ...native.deployment, weakMapSource } };
}

const sources = (await entryGraph(constructorSource, { observe: observeSources })).observations.deployment;

test("both measured sources survive a move independently of tag lookup", async () => {
  const saved = input(`
    const inspect = Function.prototype.toString;
    const key = Symbol.toStringTag;
    Object.defineProperties(Function.prototype, { [key]: { configurable: true, get() { throw 1; } } });
    Function.prototype.toString = function toString() { throw 2; };
    export const result = inspect.call(WeakMap);
    export const other = inspect.call(Object.prototype.hasOwnProperty);
    Function.prototype.toString = inspect;
    delete Function.prototype[key];
    if (result !== "function WeakMap() { [native code] }" || other !== "function hasOwnProperty() { [native code] }") throw 3;
  `);
  for (const file of [constructorSource, saved]) {
    const original = await entryGraph(file, { observe: observeSources });
    const { entry, verdict } = move(file, sources, 0);
    assert.deepEqual(verdict.deployment, sources);
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    const installed = await entryGraph(entry, { observe: observeSources });
    assert.ok(installed.modules.has("inspect.mjs"));
    assert.deepEqual(installed.observations.deployment, sources);
    assert.deepEqual({ ...installed.api }, { ...original.api });
  }
  assert.equal(move(tagFile, sources, 1).verdict.reference.reason, missingTag);
});

test("a source record cannot be transferred to another request", async () => {
  for (const change of [
    { callee: "Object.prototype.toString" },
    { receiver: "%Map%" },
    { arguments: [1] },
    { source: deployment.source },
  ]) {
    const profile = { ...sources, weakMapSource: { ...sources.weakMapSource, ...change } };
    const { verdict } = move(constructorSource, profile, 1);
    assert.equal(verdict.reference, undefined);
    assert.match(verdict.reason, /exact pinned Node/);
  }
  for (const args of ["Map", "function WeakMap() {}", "WeakMap, 1"]) {
    const file = input(`const inspect = Function.prototype.toString; export const result = inspect.call(${args});`);
    const { api } = await entryGraph(file);
    assert.equal(api.result === sources.weakMapSource.source, args === "WeakMap, 1");
    assert.equal(move(file, sources, 1).verdict.reference.reason, unsupported);
  }
});

test("an invocation through a replaced source method runs the replacement", async () => {
  const file = input(`
    const ctor = WeakMap;
    Function.prototype.toString = function toString() { throw 17; };
    Function.prototype.toString.call(ctor);
  `);
  await assert.rejects(entryGraph(file), (error) => error === 17);
  assert.equal(move(file, sources, 1).verdict.reference.end, "threw");
});

// All observers run in the entry's own VM. Do not reuse the earlier records
// from independent constructor, method or compilation fixtures.
function observeVmIntrinsics(context, previous) {
  const vm = observeNodeVm(context, previous?.vm);
  const builtin = observeBuiltin(context, previous?.builtin);
  const method = observeMethodCall()(context, previous?.method);
  const sources = observeSources(context, previous?.sources);
  assert.ok(vm.native.fn === sources.tag.native.fn && builtin.methods.tag.ctor === sources.tag.ctor);
  const deployment = {
    ...vm.deployment,
    tagLookup: builtin.deployment.tagLookup,
    inheritedCall: builtin.deployment.inheritedCall,
    weakMapToString: builtin.deployment.weakMapToString,
    weakMapSource: sources.deployment.weakMapSource,
    definePropertyTag: method.deployment.definePropertyTag,
    definePropertySource: measuredSource(vm.native, method.deployment.definePropertyTag.receiver, method.method.fn),
  };
  return { vm, builtin, method, sources, deployment };
}

const vmIntrinsics = input(`
  const getGlobal = Function("return this");
  const inspect = Function.prototype.toString;
  const ctor = getGlobal().WeakMap;
  const method = Object(Object.defineProperty);
  if (Symbol.toStringTag in ctor || Symbol.toStringTag in method) throw 1;
  if (Object.prototype.toString.call(ctor) !== "[object Function]") throw 2;
  if (Object.prototype.toString.call(method) !== "[object Function]") throw 3;
  export const source = inspect.call(ctor);
  if (source !== "function WeakMap() { [native code] }" || getGlobal() !== globalThis) throw 4;
`);
const vmBaseline = await entryGraph(vmIntrinsics, { observe: observeVmIntrinsics });

test("an isolated VM source record alone cannot answer the constructor tag probe", () => {
  assert.equal(vmBaseline.api.source, vmBaseline.observations.deployment.weakMapSource.source);
  assert.equal(move(vmIntrinsics, vmProfile, 1, vmFlags).verdict.reference.reason, missingTag);
});

test("the same VM uses each supplied observation independently", async () => {
  const profile = vmBaseline.observations.deployment;
  const { entry, verdict } = move(vmIntrinsics, profile, 0, vmFlags);
  assert.deepEqual(verdict.deployment, profile);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const installed = await entryGraph(entry, { observe: observeVmIntrinsics });
  assert.ok(installed.modules.has("inspect.mjs"));
  assert.deepEqual(installed.observations.deployment, profile);
  assert.equal(installed.api.source, vmBaseline.api.source);

  for (const [field, reason] of [
    ["definePropertyTag", missingMethodTag],
    ["weakMapToString", unsupportedTagCall],
    ["weakMapSource", unsupported],
  ]) {
    const partial = { ...profile };
    delete partial[field];
    assert.equal(move(vmIntrinsics, partial, 1, vmFlags).verdict.reference.reason, reason);
  }
  const noCall = { ...profile };
  delete noCall.inheritedCall;
  assert.deepEqual(move(vmIntrinsics, noCall, 1, vmFlags).verdict.reference.unansweredHostRef, {
    kind: "property",
    receiver: "Object.prototype.toString",
    key: "call",
  });
  const wrong = { ...profile, weakMapSource: { ...profile.weakMapSource, source: profile.source } };
  assert.equal(move(vmIntrinsics, wrong, 1, vmFlags).verdict.reference, undefined);
  const dynamic = input('const inspect = Function.prototype.toString; inspect.call(Function("return true"));');
  assert.equal(move(dynamic, profile, 1, vmFlags).verdict.reference.reason, unsupported);
});

test("the original method needs its own source even with a measured Function tag", async () => {
  const file = input(`
    const inspect = Function.prototype.toString;
    const method = Function("return this")().Object.defineProperty;
    if (Object.prototype.toString.call(method) !== "[object Function]") throw 1;
    export const source = inspect.call(method);
  `);
  const { api, observations } = await entryGraph(file, { observe: observeVmIntrinsics });
  const { deployment: profile, vm, method } = observations;
  assert.equal(api.source, Reflect.apply(vm.native.method, method.method.fn, []));
  assert.notEqual(api.source, profile.source);
  assert.notEqual(api.source, profile.weakMapSource.source);
  const { definePropertySource, ...withoutSource } = profile;
  assert.equal(api.source, definePropertySource.source);
  assert.equal(move(file, withoutSource, 1, vmFlags).verdict.reference.reason, unsupported);

  const { entry, verdict } = move(file, profile, 0, vmFlags);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.deployment, profile);
  const installed = await entryGraph(entry, { observe: observeVmIntrinsics });
  assert.ok(installed.modules.has("inspect.mjs"));
  assert.deepEqual(installed.observations.deployment, profile);
  assert.equal(installed.api.source, api.source);
});

test("saved aliases keep the three original sources across replacement and a compiled call", async () => {
  const file = input(`
    const inspect = Function.prototype.toString;
    const getGlobal = Function("return this");
    let current = getGlobal().Object.defineProperty;
    const saved = Object(current);
    current = function defineProperty() { return 7; };
    Function.prototype.toString = function toString() { throw 9; };
    export const method = inspect.call(saved);
    export const ctor = inspect.call(WeakMap);
    export const own = inspect.call(Object.prototype.hasOwnProperty);
    Function.prototype.toString = inspect;
    if (saved !== Object.defineProperty || current === saved || current() !== 7) throw 1;
    if (method !== "function defineProperty() { [native code] }") throw 2;
    if (ctor !== "function WeakMap() { [native code] }") throw 3;
    if (own !== "function hasOwnProperty() { [native code] }" || getGlobal() !== globalThis) throw 4;
  `);
  const original = await entryGraph(file, { observe: observeVmIntrinsics });
  const { vm, deployment } = original.observations;
  const { weakMapSource, definePropertySource } = deployment;
  const profile = { ...vm.deployment, weakMapSource, definePropertySource };
  const { entry, verdict } = move(file, profile, 0, vmFlags);
  assert.deepEqual(verdict.deployment, profile);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const installed = await entryGraph(entry, { observe: observeVmIntrinsics });
  assert.ok(installed.modules.has("inspect.mjs"));
  assert.deepEqual(installed.observations.deployment, deployment);
  assert.deepEqual({ ...installed.api }, { ...original.api });
  assert.equal(move(methodTagInput(false), profile, 1, vmFlags).verdict.reference.reason, missingMethodTag);
});

test("identical native text from another realm cannot replace the measured method", () => {
  const context = createContext({});
  const original = observeVmIntrinsics(context);
  const foreign = observeVmIntrinsics(createContext({}));
  assert.deepEqual(foreign.deployment.definePropertySource, original.deployment.definePropertySource);
  const { native } = original.vm;
  const other = foreign.method.method.fn;
  assert.equal(Reflect.apply(native.method, other, []), original.deployment.definePropertySource.source);
  native.object.defineProperty = other;
  assert.throws(() => observeVmIntrinsics(context, original), /changed defineProperty/);
  assert.throws(() => observeVmIntrinsics(context), /changed callable prototype chain/);
});

test("the VM rejects stale source, other receiver keys and changed call shapes before startup", () => {
  const { deployment: profile } = vmBaseline.observations;
  const { definePropertySource } = profile;
  const file = input("const inspect = Function.prototype.toString; inspect.call(Object.defineProperty);");
  for (const change of [
    { callee: "Object.prototype.toString" },
    { receiver: "%Object.defineProperties%" },
    { receiver: "defineProperty" },
    { arguments: [0] },
    { construct: true },
    { source: profile.weakMapSource.source },
    { source: definePropertySource.source + " " },
  ]) {
    const wrong = { ...profile, definePropertySource: { ...definePropertySource, ...change } };
    assert.equal(move(file, wrong, 1, vmFlags).verdict.reference, undefined);
  }
  const extra = { ...profile, definePropertiesSource: definePropertySource };
  assert.equal(move(file, extra, 1, vmFlags).verdict.reference, undefined);
  assert.equal(move(file, { ...deployment, definePropertySource }, 1).verdict.reference, undefined);
});

test("only a zero-argument call on the original method can use its source", async () => {
  for (const args of ["Object.defineProperties", "function defineProperty() {}", "Object.defineProperty, 0"]) {
    const file = input(`const inspect = Function.prototype.toString; export const source = inspect.call(${args});`);
    const { api, observations } = await entryGraph(file, { observe: observeVmIntrinsics });
    const profile = observations.deployment;
    assert.equal(api.source === profile.definePropertySource.source, args === "Object.defineProperty, 0");
    assert.equal(move(file, profile, 1, vmFlags).verdict.reference.reason, unsupported);
  }
});

test("restoring an aliased intrinsic cannot authorize a temporary same-named replacement", async () => {
  const file = input(`
    const inspect = Function.prototype.toString;
    const owner = Function("return this")().Object;
    const saved = owner.defineProperty;
    owner.defineProperty = function defineProperty() {};
    const current = Object.defineProperty;
    owner.defineProperty = saved;
    export const source = inspect.call(current);
  `);
  const { api, observations } = await entryGraph(file, { observe: observeVmIntrinsics });
  const profile = observations.deployment;
  assert.notEqual(api.source, profile.definePropertySource.source);
  assert.match(
    move(file, profile, 1, vmFlags).verdict.reference.reason,
    /written to a property of host value %Object%/
  );
});

// Only a fresh context may supply this observation. Check the actual
// identifiers too. A script-level lexical need not be a global property.
const loaderNames = ["exports", "module", "require"];

function observeLoader(context, previous) {
  const vm = observeNodeVm(context, previous);
  const root = runInContext("this", context);
  for (const name of loaderNames) {
    assert.ok(!Reflect.has(root, name), `unexpected global property ${name}`);
    assert.equal(runInContext(`"use strict"; typeof ${name}`, context), "undefined", name);
  }
  return {
    ...vm,
    flags: [...vmFlags, ...loaderNames.flatMap((name) => ["--host-promise", `typeof-undefined:${name}`])],
  };
}

test("a missing global property cannot establish the ambient typeof observation", () => {
  for (const setup of ["this.exports = {}", "Object.prototype.exports = {}"]) {
    const context = createContext({});
    runInContext(setup, context);
    assert.throws(() => observeLoader(context), /unexpected global property exports/);
    assert.equal(runInContext("typeof exports", context), "object");
  }
  const lexical = createContext({});
  runInContext("let exports = 7", lexical);
  assert.equal(Reflect.has(runInContext("this", lexical), "exports"), false);
  assert.throws(() => observeLoader(lexical), /exports/);
  const tdz = createContext({});
  assert.throws(
    () => runInContext("throw 1; let exports;", tdz),
    (error) => error === 1
  );
  assert.throws(() => observeLoader(tdz), { name: "ReferenceError" });
});

test("checking the ambient loader does not execute an accessor that throws", () => {
  const context = createContext({});
  runInContext(
    `
    let reads = 0;
    Object.defineProperty(Object.prototype, "exports", { get() { reads++; throw 37; } });
  `,
    context
  );
  assert.throws(() => observeLoader(context), /unexpected global property exports/);
  assert.equal(runInContext("reads", context), 0);
  assert.throws(
    () => runInContext("typeof exports", context),
    (error) => error === 37
  );
  assert.ok(runInContext("reads", context) > 0);
});

test("the isolated VM needs a separate observation for each ambient loader name", async () => {
  const file = input(`
    const inspect = () => [typeof exports, typeof module, typeof require];
    export const result = inspect();
    if (result[0] !== "undefined" || result[1] !== "undefined" || result[2] !== "undefined") throw 1;
  `);
  const { api, observations } = await entryGraph(file, { observe: observeLoader });
  assert.deepEqual([...api.result], ["undefined", "undefined", "undefined"]);
  const { flags, deployment } = observations;
  const partial = [...vmFlags];
  for (const name of loaderNames) {
    const { verdict } = move(file, deployment, 1, [...partial, "--host-promise", `global-property-undefined:${name}`]);
    assert.equal(verdict.reference.reason, `typeof ${name}`);
    partial.push("--host-promise", `typeof-undefined:${name}`);
  }
  const { entry, verdict } = move(file, deployment, 0, flags);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const installed = await entryGraph(entry, { observe: observeLoader });
  assert.ok(installed.modules.has("inspect.mjs"));
  assert.deepEqual([...installed.api.result], [...api.result]);
});

test("a loader type observation neither reads the value nor overrides a local binding", async () => {
  const file = input(`
    const inspect = (exports) => typeof exports;
    export const result = inspect(7);
    if (result !== "number") throw 1;
  `);
  const { api, observations } = await entryGraph(file, { observe: observeLoader });
  const { deployment, flags } = observations;
  const { entry } = move(file, deployment, 0, flags);
  assert.equal(api.result, "number");
  assert.equal((await entryGraph(entry, { observe: observeLoader })).api.result, api.result);
  const direct = input("const read = () => exports; export const result = read();");
  await assert.rejects(entryGraph(direct), { name: "ReferenceError" });
  assert.deepEqual(move(direct, deployment, 1, flags).verdict.reference.unansweredHostRef, {
    kind: "binding",
    name: "exports",
  });
  const early = input("const marker = 1; export const result = typeof exports; let exports;");
  await assert.rejects(entryGraph(early), { name: "ReferenceError" });
  const refused = move(early, deployment, 1, flags).verdict;
  assert.equal(refused.reference?.cause, "engine-error", refused.reason);
});

test("temporary inherited bindings invalidate an isolated type observation before deletion", async () => {
  for (const [install, expected] of [
    ["alias.exports = 7;", "number"],
    ['Object.defineProperty(alias, "exports", { configurable: true, get() { throw 37; } });', 37],
  ]) {
    const file = input(`
      const inspect = () => typeof exports;
      function run(alias) {
        ${install}
        try { return inspect(); }
        catch (error) { return error; }
        finally { delete alias.exports; }
      }
      export const result = run(Object.prototype);
    `);
    const { api, observations } = await entryGraph(file, { observe: observeLoader });
    assert.equal(api.result, expected);
    const { verdict } = move(file, observations.deployment, 1, observations.flags);
    assert.equal(verdict.reference?.cause, "promise-violated", verdict.reason);
    assert.equal(verdict.reference.reason, "typeof-undefined:exports");
  }
});

test("an isolated type observation leaves unrelated keys writable and the global object opaque", async () => {
  const safe = input(`
    const inspect = () => typeof exports;
    Object.prototype.unrelated = 7;
    export const result = inspect();
    if (result !== "undefined" || ({}).unrelated !== 7) throw 1;
  `);
  const { api, observations } = await entryGraph(safe, { observe: observeLoader });
  const { deployment, flags } = observations;
  const { entry } = move(safe, deployment, 0, flags);
  assert.equal((await entryGraph(entry, { observe: observeLoader })).api.result, api.result);
  const write = input(`
    const root = Function("return this")();
    root.exports = 7;
    export const result = typeof exports;
    delete root.exports;
  `);
  assert.equal((await entryGraph(write, { observe: observeLoader })).api.result, "number");
  assert.match(move(write, deployment, 1, flags).verdict.reference.reason, /host value globalThis is written/);
  const read = input("const root = globalThis; export const result = root.exports;");
  assert.deepEqual(move(read, deployment, 1, flags).verdict.reference.unansweredHostRef, {
    kind: "property",
    receiver: "globalThis",
    key: "exports",
  });
});

test("the guard follows the selected promise, including the fixed require promise", async () => {
  const file = input(`
    const owner = Object.prototype;
    owner.require = 7;
    export const result = ({}).require;
    delete owner.require;
  `);
  const { api, observations } = await entryGraph(file, { observe: observeLoader });
  assert.equal(api.result, 7);
  const { entry } = move(file, observations.deployment, 0, vmFlags);
  assert.equal((await entryGraph(entry, { observe: observeLoader })).api.result, api.result);
  const id = "typeof-require-undefined";
  const { verdict } = move(file, observations.deployment, 1, [...vmFlags, "--host-promise", id]);
  assert.equal(verdict.reference?.cause, "promise-violated", verdict.reason);
  assert.equal(verdict.reference.reason, id);
});

const createProbe = input(`
  const inspect = Function.prototype.toString;
  const saved = Object(Object.create);
  if (Symbol.toStringTag in saved) throw 1;
  if (Object.prototype.toString.call(saved) !== "[object Function]") throw 2;
  export const source = inspect.call(saved);
  if (source !== "function create() { [native code] }") throw 3;
`);
const missingCreateTag = "a symbol property of host value %Object.create%";

test("observations on other methods cannot answer the create probe", async () => {
  const { api, observations } = await entryGraph(createProbe, { observe: observeVmIntrinsics });
  assert.equal(api.source, "function create() { [native code] }");
  assert.equal(move(createProbe, observations.deployment, 1, vmFlags).verdict.reference.reason, missingCreateTag);
});

function observeCreate(context, previous) {
  const vm = observeNodeVm(context, previous?.vm);
  const methods = toStringCall(context, previous?.methods);
  const { native } = vm;
  const fn = Reflect.getOwnPropertyDescriptor(native.object, "create")?.value;
  assert.ok(typeof fn === "function" && (!previous || fn === previous.fn), "changed Object.create");
  assert.ok(!isProxy(fn) && !Array.isArray(fn) && !isArgumentsObject(fn));
  assert.ok(Reflect.getOwnPropertyDescriptor(fn, Symbol.toStringTag) === undefined, "unexpected create tag");
  const createTag = {
    receiver: "%Object.create%",
    key: "Symbol.toStringTag",
    prototype: "%Function.prototype%",
    own: false,
    ordinaryCallable: true,
  };
  const deployment = {
    ...vm.deployment,
    inheritedCall: methods.deployment.inheritedCall,
    createTag,
    createSource: measuredSource(native, createTag.receiver, fn),
  };
  return { vm, methods, fn, deployment };
}

test("the isolated create probe needs separate presence, callable, call and source observations", async () => {
  const original = await entryGraph(createProbe, { observe: observeCreate });
  const { deployment: profile } = original.observations;
  const { entry, verdict } = move(createProbe, profile, 0, vmFlags);
  assert.deepEqual(verdict.deployment, profile);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const installed = await entryGraph(entry, { observe: observeCreate });
  assert.ok(installed.modules.has("inspect.mjs"));
  assert.deepEqual(installed.observations.deployment, profile);
  assert.equal(installed.api.source, original.api.source);
  for (const [field, reason] of [
    ["createTag", missingCreateTag],
    ["inheritedCall", "unsupported host reference Object.prototype.toString.call"],
    ["createSource", unsupported],
  ]) {
    const reduced = { ...profile };
    delete reduced[field];
    assert.equal(move(createProbe, reduced, 1, vmFlags).verdict.reference.reason, reason);
  }
  const presence = { ...profile, createTag: { ...profile.createTag } };
  delete presence.createTag.ordinaryCallable;
  assert.equal(move(createProbe, presence, 1, vmFlags).verdict.reference.reason, unsupportedTagCall);
});

test("the create source needs no tag observation, even with an inherited getter", async () => {
  const file = input(`
    const inspect = Function.prototype.toString;
    const key = Symbol.toStringTag;
    Object.defineProperties(Function.prototype, { [key]: { configurable: true, get() { throw 37; } } });
    export const source = inspect.call(Object.create);
    delete Function.prototype[key];
  `);
  const { api, observations } = await entryGraph(file, { observe: observeCreate });
  const {
    vm,
    deployment: { createSource },
  } = observations;
  assert.equal(api.source, createSource.source);
  assert.equal(move(file, vm.deployment, 1, vmFlags).verdict.reference.reason, unsupported);
  const { entry } = move(file, { ...vm.deployment, createSource }, 0, vmFlags);
  assert.equal((await entryGraph(entry, { observe: observeCreate })).api.source, api.source);
});

test("the create tag follows inherited accessors without a source observation", async () => {
  for (const owner of ["Function.prototype", "Object.prototype"]) {
    const setup = `
      const saved = Object.create;
      const key = Symbol.toStringTag;
      Object.defineProperties(${owner}, { [key]: { configurable: true, get() { throw 37; } } });
      if (!(key in saved)) throw 1;
    `;
    const deleted = input(
      setup +
        `
      delete ${owner}[key];
      if (key in saved || Object.prototype.toString.call(saved) !== "[object Function]") throw 2;
    `
    );
    const { observations } = await entryGraph(deleted, { observe: observeCreate });
    const {
      vm,
      deployment: { createTag, inheritedCall },
    } = observations;
    const profile = { ...vm.deployment, createTag, inheritedCall };
    const { entry } = move(deleted, profile, 0, vmFlags);
    await entryGraph(entry, { observe: observeCreate });
    const read = input(setup + "Object.prototype.toString.call(saved);");
    await assert.rejects(entryGraph(read, { observe: observeCreate }), (error) => error === 37);
    assert.equal(move(read, profile, 1, vmFlags).verdict.reference.reason, unsupportedTagCall);
  }
});

test("create records authorize only the observed symbol, source, receiver and realm", () => {
  const profile = observeCreate(createContext({})).deployment;
  for (const [field, changed] of [
    ["createTag", { receiver: "%Object.defineProperty%" }],
    ["createTag", { prototype: "%Object.prototype%" }],
    ["createTag", { key: "Symbol.iterator" }],
    ["createSource", { receiver: "%Object.defineProperty%" }],
    ["createSource", { source: profile.createSource.source + " " }],
    ["createSource", { arguments: [0] }],
    ["createSource", { callee: "Object.prototype.toString" }],
  ]) {
    const wrong = { ...profile, [field]: { ...profile[field], ...changed } };
    assert.equal(move(createProbe, wrong, 1, vmFlags).verdict.reference, undefined);
  }
  for (const key of ["createSource", "createTag"]) {
    assert.equal(move(createProbe, { ...deployment, [key]: profile[key] }, 1).verdict.reference, undefined);
  }
  for (const expr of ["fn[Symbol.toStringTag]", "Symbol.iterator in fn"]) {
    const file = input(`const fn = Object.create; ${expr};`);
    assert.equal(move(file, profile, 1, vmFlags).verdict.reference.reason, missingCreateTag);
  }
  for (const args of ["function create() {}", "Object.create, 1", "Object.defineProperty"]) {
    const file = input(`const inspect = Function.prototype.toString; inspect.call(${args});`);
    assert.equal(move(file, profile, 1, vmFlags).verdict.reference.reason, unsupported);
  }
});

test("matching endpoint source strings cannot validate a changed create identity", async () => {
  const context = createContext({});
  const original = observeCreate(context);
  const foreign = observeCreate(createContext({}));
  assert.deepEqual(original.deployment.createSource, foreign.deployment.createSource);
  original.vm.native.object.create = foreign.fn;
  assert.throws(() => observeCreate(context, original), /changed Object.create/);
  const file = input(`
    const owner = Object;
    const saved = owner.create;
    owner.create = function create() {};
    const current = owner.create;
    owner.create = saved;
    export const changed = current !== saved;
  `);
  const { api, observations } = await entryGraph(file, { observe: observeCreate });
  assert.equal(api.changed, true);
  assert.match(
    move(file, observations.deployment, 1, vmFlags).verdict.reference.reason,
    /written to a property of host value %Object%/
  );
});

function constructorProbe(name) {
  return input(`
    const inspect = Function.prototype.toString;
    const saved = Object(globalThis.${name});
    if (Symbol.toStringTag in saved) throw 1;
    if (Object.prototype.toString.call(saved) !== "[object Function]") throw 2;
    export const source = inspect.call(saved);
    if (source !== "function ${name}() { [native code] }") throw 3;
  `);
}

test("a measured WeakMap constructor cannot answer the Map tag or source probes", async () => {
  const file = constructorProbe("Map");
  const { api, observations } = await entryGraph(file, { observe: observeVmIntrinsics });
  assert.equal(api.source, "function Map() { [native code] }");
  const { deployment: profile } = observations;
  assert.equal(move(file, profile, 1, vmFlags).verdict.reference.reason, "a symbol property of host value %Map%");
  const source = input("const inspect = Function.prototype.toString; inspect.call(Map);");
  assert.equal(move(source, profile, 1, vmFlags).verdict.reference.reason, unsupported);
});

function constructorObservations(native, name, fn) {
  assert.ok(!isProxy(fn) && !Array.isArray(fn) && !isArgumentsObject(fn));
  assert.equal(Reflect.getOwnPropertyDescriptor(fn, Symbol.toStringTag), undefined);
  const field = name[0].toLowerCase() + name.slice(1);
  const receiver = `%${name}%`;
  return {
    [field + "Tag"]: {
      receiver,
      key: "Symbol.toStringTag",
      prototype: "%Function.prototype%",
      own: false,
      ordinaryCallable: true,
    },
    [field + "Source"]: measuredSource(native, receiver, fn),
  };
}

function observeConstructors(names) {
  return (context, previous) => {
    const vm = observeNodeVm(context, previous?.vm);
    const methods = toStringCall(context, previous?.methods);
    const root = runInContext("this", context);
    const constructors = {};
    const deployment = { ...vm.deployment, inheritedCall: methods.deployment.inheritedCall };
    for (const name of names) {
      const fn = Reflect.getOwnPropertyDescriptor(root, name)?.value;
      assert.ok(typeof fn === "function" && (!previous || fn === previous.constructors[name]), "changed constructor");
      constructors[name] = fn;
      Object.assign(deployment, constructorObservations(vm.native, name, fn));
    }
    return { vm, methods, constructors, deployment };
  };
}

test("isolated collection constructors require their own measured tag and source", async () => {
  for (const name of ["Map", "Set"]) {
    const file = constructorProbe(name);
    const observe = observeConstructors([name]);
    const { api, observations } = await entryGraph(file, { observe });
    const profile = observations.deployment;
    const { entry, verdict } = move(file, profile, 0, vmFlags);
    assert.deepEqual(verdict.deployment, profile);
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    const installed = await entryGraph(entry, { observe });
    assert.ok(installed.modules.has("inspect.mjs"));
    assert.equal(installed.api.source, api.source);
    assert.deepEqual(installed.observations.deployment, profile);
    const field = name.toLowerCase();
    const source = input(`const inspect = Function.prototype.toString; export const result = inspect.call(${name});`);
    const tag = input(`const ctor = ${name}; export const result = Symbol.toStringTag in ctor;`);
    const sourceOnly = { ...observations.vm.deployment, [field + "Source"]: profile[field + "Source"] };
    const tagOnly = { ...observations.vm.deployment, [field + "Tag"]: profile[field + "Tag"] };
    const sourceMove = move(source, sourceOnly, 0, vmFlags);
    const tagMove = move(tag, tagOnly, 0, vmFlags);
    assert.equal((await entryGraph(sourceMove.entry, { observe })).api.result, api.source);
    assert.equal((await entryGraph(tagMove.entry, { observe })).api.result, false);
    assert.equal(move(source, tagOnly, 1, vmFlags).verdict.reference.reason, unsupported);
    assert.equal(
      move(tag, sourceOnly, 1, vmFlags).verdict.reference.reason,
      `a symbol property of host value %${name}%`
    );
  }
});

test("equal constructor source in a second realm cannot establish the original identity", () => {
  const observe = observeConstructors(["Map", "Set"]);
  const context = createContext({});
  const original = observe(context);
  const foreign = observe(createContext({}));
  assert.deepEqual(original.deployment, foreign.deployment);
  context.Map = foreign.constructors.Map;
  assert.throws(() => observe(context, original), /changed constructor/);
});

test("each constructor observation has one operation and one exact identity", () => {
  const { deployment: profile } = observeConstructors(["Map", "Set"])(createContext({}));
  const probe = constructorProbe("Map");
  for (const [field, reason] of [
    ["mapTag", "a symbol property of host value %Map%"],
    ["mapSource", unsupported],
    ["inheritedCall", "unsupported host reference Object.prototype.toString.call"],
  ]) {
    const incomplete = { ...profile };
    delete incomplete[field];
    assert.equal(move(probe, incomplete, 1, vmFlags).verdict.reference.reason, reason);
  }
  const presence = { ...profile, mapTag: { ...profile.mapTag } };
  delete presence.mapTag.ordinaryCallable;
  assert.equal(move(probe, presence, 1, vmFlags).verdict.reference.reason, unsupportedTagCall);
  for (const changed of [
    { mapTag: profile.setTag },
    { mapTag: { ...profile.mapTag, key: "Symbol.iterator" } },
    { mapSource: profile.setSource },
    { mapSource: { ...profile.mapSource, source: profile.setSource.source } },
    { mapSource: { ...profile.mapSource, arguments: [1] } },
  ]) {
    assert.equal(move(probe, { ...profile, ...changed }, 1, vmFlags).verdict.reference, undefined);
  }
  for (const field of ["mapTag", "mapSource"]) {
    assert.equal(move(probe, { ...deployment, [field]: profile[field] }, 1).verdict.reference, undefined);
  }
  const other = observeConstructors(["WeakSet"])(createContext({})).deployment;
  for (const field of ["weakSetTag", "weakSetSource"]) {
    assert.equal(move(probe, { ...profile, [field]: other[field] }, 1, vmFlags).verdict.reference, undefined);
  }
  for (const expr of ["ctor[Symbol.toStringTag]", "Symbol.iterator in ctor"]) {
    const file = input(`const ctor = Map; ${expr};`);
    assert.equal(move(file, profile, 1, vmFlags).verdict.reference.reason, "a symbol property of host value %Map%");
  }
});

test("saved constructor aliases keep their source while live tags and methods change", async () => {
  const observe = observeConstructors(["Map", "Set"]);
  const file = input(`
    const inspect = Function.prototype.toString;
    let current = Map;
    const saved = current;
    current = Set;
    const key = Symbol.toStringTag;
    Object.defineProperties(Function.prototype, { [key]: { configurable: true, get() { throw 37; } } });
    if (!(key in saved) || !(key in current)) throw 1;
    export const source = inspect.call(saved);
    delete Function.prototype[key];
    if (key in saved || Object.prototype.toString.call(current) !== "[object Function]") throw 2;
    if (inspect.call(current) === source || saved !== Map) throw 3;
  `);
  const { api, observations } = await entryGraph(file, { observe });
  const { entry } = move(file, observations.deployment, 0, vmFlags);
  assert.equal((await entryGraph(entry, { observe })).api.source, api.source);
  for (const owner of ["Function.prototype", "Object.prototype"]) {
    const changed = input(`
      const saved = Map;
      const key = Symbol.toStringTag;
      Object.defineProperties(${owner}, { [key]: { configurable: true, get() { throw 37; } } });
      Object.prototype.toString.call(saved);
    `);
    await assert.rejects(entryGraph(changed), (error) => error === 37);
    assert.equal(move(changed, observations.deployment, 1, vmFlags).verdict.reference.reason, unsupportedTagCall);
  }
});

test("only the measured original Object constructor has its source, without tag evidence", async () => {
  function observe(context, previous) {
    const vm = observeNodeVm(context, previous?.vm);
    const objectSource = measuredSource(vm.native, "%Object%", vm.native.object);
    return { vm, deployment: { ...vm.deployment, objectSource } };
  }
  const file = input(`
    const inspect = Function.prototype.toString;
    const saved = globalThis.Object;
    if (saved !== Object) throw 1;
    export const source = inspect.call(saved);
    if (source !== "function Object() { [native code] }") throw 2;
  `);
  const { api, observations } = await entryGraph(file, { observe });
  const profile = observations.deployment;
  assert.equal(api.source, profile.objectSource.source);
  const { entry, verdict } = move(file, profile, 0, vmFlags);
  assert.deepEqual(verdict.deployment, profile);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const installed = await entryGraph(entry, { observe });
  assert.ok(installed.modules.has("inspect.mjs"));
  assert.notEqual(installed.observations.vm.native.object, observations.vm.native.object);
  assert.deepEqual(installed.observations.deployment, profile);
  assert.equal(installed.api.source, api.source);
  assert.equal(move(file, observations.vm.deployment, 1, vmFlags).verdict.reference.reason, unsupported);
  const other = observeCreate(createContext({})).deployment;
  assert.equal(move(file, other, 1, vmFlags).verdict.reference.reason, unsupported);
  const bad = { ...profile, objectSource: other.createSource };
  assert.equal(move(file, bad, 1, vmFlags).verdict.reference, undefined);
  assert.equal(move(file, { ...deployment, objectSource: profile.objectSource }, 1).verdict.reference, undefined);
  for (const args of ["Object, 0", "function Object() {}", "Object.create"]) {
    const call = input(`const inspect = Function.prototype.toString; inspect.call(${args});`);
    assert.equal(move(call, profile, 1, vmFlags).verdict.reference.reason, unsupported);
  }
  const presence = input("const ctor = Object; Symbol.toStringTag in ctor;");
  assert.equal(
    move(presence, profile, 1, vmFlags).verdict.reference.reason,
    "a symbol property of host value %Object%"
  );
});

function observeDataView(context, previous) {
  const vm = observeNodeVm(context, previous?.vm);
  const root = runInContext("this", context);
  const descriptor = Reflect.getOwnPropertyDescriptor(root, "DataView");
  assert.ok(descriptor && Object.hasOwn(descriptor, "value"), "expected own DataView data property");
  const ctor = descriptor.value;
  assert.ok(typeof ctor === "function" && !isProxy(ctor) && (!previous || previous.ctor === ctor), "changed DataView");
  assert.ok(descriptor.writable && !descriptor.enumerable && descriptor.configurable, "changed DataView descriptor");
  assert.ok(Reflect.getPrototypeOf(ctor) === vm.native.functionProto, "changed DataView prototype");
  const { writable, enumerable, configurable } = descriptor;
  const DataView = {
    receiver: "globalThis",
    value: "%DataView%",
    writable,
    enumerable,
    configurable,
    prototype: "%Function.prototype%",
  };
  return { vm, ctor, deployment: { ...vm.deployment, globalConstructors: { DataView } } };
}

test("the global DataView data property is independent of lexical resolution", () => {
  const context = createContext({});
  const original = observeDataView(context);
  assert.equal(runInContext("DataView", context), original.ctor);
  assert.equal(runInContext("typeof DataView", context), "function");
  runInContext("let DataView = 7;", context);
  assert.equal(runInContext("DataView", context), 7);
  assert.equal(observeDataView(context, original).ctor, original.ctor);
  assert.equal(runInContext("globalThis.DataView", context), original.ctor);
  for (const expr of ["globalThis.DataView", "DataView", "typeof DataView"]) {
    const file = input(`const read = ${expr}; if (!read) throw 1;`);
    const { reference } = move(file, original.vm.deployment, 1, vmFlags).verdict;
    assert.equal(reference.end, "stopped");
    assert.match(reference.reason, /DataView/);
  }
});

test("only a measured VM property supplies the constructor through aliases and shadowing", async () => {
  const file = input(`
    const root = Function("return this")();
    const saved = root.DataView;
    function local(DataView) { return DataView; }
    if (typeof saved !== "function" || saved !== globalThis.DataView || local(7) !== 7) throw 1;
    export const result = saved === root.DataView;
  `);
  const { api, observations } = await entryGraph(file, { observe: observeDataView });
  const profile = observations.deployment;
  const { entry, verdict } = move(file, profile, 0, vmFlags);
  assert.deepEqual(verdict.deployment, profile);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const installed = await entryGraph(entry, { observe: observeDataView });
  assert.equal(installed.api.result, api.result);
  assert.deepEqual(installed.observations.deployment, profile);
  for (const expr of ["DataView", "typeof DataView", "globalThis.ArrayBuffer"]) {
    const read = input(`const value = ${expr}; if (!value) throw 1;`);
    assert.equal(move(read, profile, 1, vmFlags).verdict.reference.end, "stopped");
  }
  const plain = input("const ctor = globalThis.DataView; if (!ctor) throw 1;");
  const { globalConstructors } = profile;
  for (const changed of [
    { receiver: "Object" },
    { value: "%Map%" },
    { enumerable: true },
    { prototype: "%Object.prototype%" },
  ]) {
    const missing = { DataView: { ...globalConstructors.DataView, ...changed } };
    assert.equal(move(plain, { ...profile, globalConstructors: missing }, 1, vmFlags).verdict.reference, undefined);
  }
  assert.equal(move(plain, { ...deployment, globalConstructors }, 1).verdict.reference, undefined);
  const denied = [...vmFlags, "--host-promise", "global-property-undefined:DataView"];
  assert.equal(move(plain, profile, 1, denied).verdict.reference, undefined);
});

test("a changed constructor, getter or prototype cannot stand in for the measured data property", async () => {
  for (const setup of [
    "delete this.DataView;",
    "Object.setPrototypeOf(DataView, null);",
    "Object.defineProperty(this, 'DataView', {get(){ throw 37; }});",
    "this.DataView = function DataView() {};",
  ]) {
    const context = createContext({});
    const original = observeDataView(context);
    runInContext(setup, context);
    assert.throws(() => observeDataView(context, original), /DataView/);
  }
  const file = input(`
    const root = globalThis;
    const saved = root.DataView;
    root.DataView = function DataView() {};
    export const changed = root.DataView !== saved;
    Object.defineProperty(root, "DataView", { value: saved, writable: true, configurable: true, enumerable: false });
  `);
  const { api, observations } = await entryGraph(file, { observe: observeDataView });
  assert.equal(api.changed, true);
  assert.equal(move(file, observations.deployment, 1, vmFlags).verdict.reference.end, "stopped");
});

test("Object returns the measured DataView constructor after evaluating all arguments", async () => {
  const file = input(`
    const saved = globalThis.DataView;
    let effects = 0;
    const converted = Object(saved, ++effects);
    if (converted !== saved || converted !== globalThis.DataView || effects !== 1) throw 1;
    export const kind = typeof converted;
  `);
  const { api, observations } = await entryGraph(file, { observe: observeDataView });
  assert.equal(api.kind, "function");
  const { entry, verdict } = move(file, observations.deployment, 0, vmFlags);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.equal((await entryGraph(entry, { observe: observeDataView })).api.kind, api.kind);
  for (const [expr, reason] of [
    ["Symbol.toStringTag in ctor", "a symbol property of host value %DataView%"],
    ["Function.prototype.toString.call(ctor)", unsupported],
    ["ctor()", "unimplemented host function %DataView%"],
    ["new ctor()", "unimplemented host constructor %DataView%"],
  ]) {
    const file = input(`const ctor = Object(globalThis.DataView); ${expr};`);
    assert.equal(move(file, observations.deployment, 1, vmFlags).verdict.reference.reason, reason);
  }
});

const dataViewProbe = constructorProbe("DataView");

function observeDataViewProbes(context, previous) {
  const view = observeDataView(context, previous?.view);
  const methods = toStringCall(context, previous?.methods);
  const deployment = {
    ...view.deployment,
    inheritedCall: methods.deployment.inheritedCall,
    ...constructorObservations(view.vm.native, "DataView", view.ctor),
  };
  return { view, methods, deployment };
}

test("property identity, live tag, inherited call and source are separate observations", async () => {
  const observe = observeDataViewProbes;
  const { api, observations } = await entryGraph(dataViewProbe, { observe });
  const profile = observations.deployment;
  const { entry, verdict } = move(dataViewProbe, profile, 0, vmFlags);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.deployment, profile);
  const installed = await entryGraph(entry, { observe });
  assert.deepEqual(installed.observations.deployment, profile);
  assert.equal(installed.api.source, api.source);
  for (const [key, reason] of [
    ["dataViewTag", "a symbol property of host value %DataView%"],
    ["dataViewSource", unsupported],
    ["inheritedCall", "unsupported host reference Object.prototype.toString.call"],
  ]) {
    const incomplete = { ...profile };
    delete incomplete[key];
    assert.equal(move(dataViewProbe, incomplete, 1, vmFlags).verdict.reference.reason, reason);
  }
  const wrong = { ...profile, dataViewSource: { ...profile.dataViewSource, receiver: "%Map%" } };
  assert.equal(move(dataViewProbe, wrong, 1, vmFlags).verdict.reference, undefined);
  const noProperty = { ...profile };
  delete noProperty.globalConstructors;
  assert.equal(move(dataViewProbe, noProperty, 1, vmFlags).verdict.reference, undefined);
  const setup = `
    const saved = globalThis.DataView;
    const key = Symbol.toStringTag;
    Object.defineProperties(Function.prototype, { [key]: { configurable: true, get() { throw 37; } } });
    if (!(key in saved)) throw 1;
  `;
  const changed = input(setup + "Object.prototype.toString.call(saved);");
  await assert.rejects(entryGraph(changed), (error) => error === 37);
  assert.equal(move(changed, profile, 1, vmFlags).verdict.reference.reason, unsupportedTagCall);
  const restored = input(
    setup +
      `
    delete Function.prototype[key];
    if (key in saved || Object.prototype.toString.call(saved) !== "[object Function]") throw 2;
  `
  );
  await entryGraph(restored, { observe });
  const restoredMove = move(restored, profile, 0, vmFlags);
  await entryGraph(restoredMove.entry, { observe });
});
