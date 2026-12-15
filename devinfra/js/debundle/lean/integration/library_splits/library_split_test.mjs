import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { entryGraph, isolatedHost } from "./entry_graph.mjs";
import { smoke, zodSmoke } from "./smoke.mjs";

const freshGlobals = ["__zod_globalConfig", "__zod_globalRegistry"];
const zodHost = [
  "--host-promise",
  "ecmascript",
  "--host-promise",
  "ecmascript-global",
  "--host-promise",
  "native-object-freeze",
  "--reference-error-realm",
  "node",
  "--reference-string-compilation",
  "--reference-absent-global",
  "navigator",
  ...freshGlobals.flatMap((key) => ["--reference-fresh-global", key]),
];

// These observations bracket entry evaluation in each fresh VM. They sample
// the host promises at those points; they cannot rule out temporary changes.
function observeZodRealm(context, previous) {
  const root = vm.runInContext("this", context);
  if (!previous) {
    for (const key of freshGlobals) assert.ok(!(key in root), key);
  }
  assert.ok(!("navigator" in root));
  assert.equal(vm.runInContext("typeof navigator", context), "undefined");

  // ecmascript-global relates identifier reads to own data properties.
  const names = `globalThis Object Array RegExp Symbol Math Reflect Function Error Promise
    Map Set WeakSet WeakMap FinalizationRegistry Date String Number Proxy parseFloat parseInt encodeURIComponent
    Int8Array Uint8Array Uint8ClampedArray Int16Array Uint16Array Int32Array Uint32Array BigInt64Array BigUint64Array`;
  const bindings = {};
  for (const key of names.split(/\s+/)) {
    const value = Object.getOwnPropertyDescriptor(root, key)?.value;
    assert.notEqual(value, undefined, key);
    if (previous) assert.equal(value, previous.bindings[key], key);
    assert.equal(vm.runInContext(key, context), value, key);
    bindings[key] = value;
  }
  assert.equal(bindings.globalThis, root);
  assert.equal(vm.runInContext('new Function("return this")()', context), root);

  const error = Object.getOwnPropertyDescriptors(bindings.Error);
  assert.deepEqual(Reflect.ownKeys(error), ["length", "name", "prototype", "captureStackTrace", "stackTraceLimit"]);
  assert.equal(typeof error.captureStackTrace.value, "function");
  assert.equal(error.stackTraceLimit.value, 10);
  const errorProto = Object.getOwnPropertyDescriptors(error.prototype.value);
  assert.deepEqual(Reflect.ownKeys(errorProto), ["constructor", "name", "message", "toString"]);
  assert.equal(errorProto.constructor.value, bindings.Error);

  const symbol = bindings.Symbol.prototype;
  const methods = [
    Object.getOwnPropertyDescriptor(bindings.Object, "freeze")?.value,
    Object.getOwnPropertyDescriptor(symbol, "toString")?.value,
    Object.getOwnPropertyDescriptor(symbol, "valueOf")?.value,
  ];
  for (const method of methods) assert.equal(typeof method, "function");
  return { bindings, error, errorProto, methods };
}

const input = path.resolve(process.argv[2]);
const library = path.basename(input, ".mjs");
const spec = path.join(import.meta.dirname, library);
const out = path.join(process.env.TEST_TMPDIR, "split");
const baseline = await smoke(library, input);
assert.ok(baseline.ok, baseline.error);

// A clean ECMAScript realm has no host aliases or shared polyfill registry.
// The Function constructor may recover this realm's own global object.
const lodashAbsent = ["global", "self", "__core-js_shared__"];
const lodashHost = [
  "--host-promise",
  "ecmascript",
  "--host-promise",
  "ecmascript-global",
  "--reference-string-compilation",
  ...lodashAbsent.flatMap((key) => ["--reference-absent-global", key]),
];
const flags = { lodash: lodashHost, semver: isolatedHost, zod: zodHost }[library] ?? ["--host-promise", "ecmascript"];
function split(options, output, status) {
  const run = spawnSync(
    process.env.OPERATIONS,
    [
      ...options,
      "--spec-config",
      path.join(spec, "config.yaml"),
      "--modules-root",
      path.join(spec, "modules"),
      "--chunk",
      `main=${library}.mjs`,
      input,
      output,
    ],
    { encoding: "utf8" }
  );
  assert.ifError(run.error);
  assert.equal(run.status, status, run.stdout + run.stderr);
  return JSON.parse(run.stdout);
}

const verdict = split(flags, out, library === "lodash" ? 1 : 0);
assert.equal(verdict.mode, "certified-startup");
assert.equal(verdict.guarantee, "all-outcomes");
let emitted = out;
if (library === "lodash") {
  // Builtin function source is implementation-defined. The reference world
  // cannot supply it; even an exact movement proof must leave no output.
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.cause, "reference-world");
  assert.match(verdict.reference.reason, /Function\.prototype\.toString/);
  assert.deepEqual(verdict.referenceAbsentGlobals, lodashAbsent);
  assert.equal(verdict.referenceStringCompilation, true);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);

  // Compare the unmodified entry in an independent realm with no injected values.
  const { api } = await entryGraph(input, {
    observe(context) {
      const root = vm.runInContext("globalThis", context);
      for (const key of lodashAbsent) assert.ok(!(key in root), key);
      assert.equal(vm.runInContext('Function("return this")()', context), root);
    },
  });
  assert.deepEqual(structuredClone(api.chunk([1, 2, 3], 2)), baseline.value.chunks);
  assert.deepEqual(structuredClone(api.groupBy([1, 2, 3], (n) => n % 2)), baseline.value.groups);

  // Separate placement smoke only. Never use these files as strict output.
  emitted = path.join(process.env.TEST_TMPDIR, "lodash-preview");
  const preview = split(["--placement-only"], emitted, 0);
  assert.equal(preview.status, "accepted");
  assert.equal(preview.mode, "placement-only");
  assert.equal(preview.certificateStartup, undefined);
} else {
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
}

const entry = path.join(emitted, path.basename(input));
const observe = library === "zod" ? observeZodRealm : undefined;
const graph = await entryGraph(entry, { observe });
assert.ok(graph.modules.size > 1, "entry did not load a split");
if (library === "zod") {
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.referenceErrorRealm, "node");
  assert.equal(verdict.referenceStringCompilation, true);
  assert.deepEqual(verdict.referenceFreshGlobals, freshGlobals);
  assert.deepEqual(verdict.referenceAbsentGlobals, ["navigator"]);

  const original = await entryGraph(input, { observe });
  // Compare plain results across realms without requiring shared prototypes.
  const expected = structuredClone(zodSmoke(original.api));
  assert.deepEqual(expected, [{ name: "sample" }, false]);
  assert.deepEqual(structuredClone(zodSmoke(graph.api)), expected);
  assert.deepEqual(baseline.value, expected);
}
// Also exercise ordinary Node ESM, separately from the isolated host promises.
assert.deepEqual(await smoke(library, entry), baseline);
