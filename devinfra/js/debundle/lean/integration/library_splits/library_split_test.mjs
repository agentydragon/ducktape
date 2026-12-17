import assert from "node:assert/strict";
import { cpSync, existsSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { entryGraph, isolatedHost } from "./entry_graph.mjs";
import { runSplit } from "./operations_ladder/replay.mjs";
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

function validateTimes(api) {
  const schema = api.z.object({
    name: api.z.string().min(2),
    occurredAt: api.z.iso.datetime({ offset: true, precision: 0 }),
    startedAt: api.z.iso.time({ precision: 0 }),
  });
  const good = {
    name: "Ada",
    occurredAt: "2030-02-28T21:30:00+02:00",
    startedAt: "21:30:00",
  };
  const bad = { name: "A", occurredAt: "2030-02-30T21:30:00+02:00", startedAt: "21:30" };
  const parsed = schema.parse(good);
  const safe = schema.safeParse(bad);
  assert.equal(safe.success, false);
  const issueSummary = (error) =>
    error.issues.map(({ code, path: issuePath, message }) => ({
      code,
      path: [...issuePath],
      message,
    }));
  let thrown;
  try {
    schema.parse(bad);
  } catch (error) {
    thrown = { name: error.name, message: error.message, issues: issueSummary(error) };
  }
  assert.ok(thrown, "parse of invalid data must throw");
  const error = safe.error;
  return {
    parsed,
    withoutStart: schema.omit({ startedAt: true }).parse(good),
    safe: { success: safe.success, issues: issueSummary(error) },
    thrown,
    formatted: {
      flatten: api.z.flattenError(error),
      format: api.z.formatError(error),
      tree: api.z.treeifyError(error),
      pretty: api.z.prettifyError(error),
      methodFlatten: error.flatten(),
      methodFormat: error.format(),
    },
  };
}

function validateObjectUnknownKeys(api) {
  const schema = api.z.object({ name: api.z.string() });
  const input = { name: "Ada", extra: true };
  const strict = schema.strict().safeParse(input);
  assert.equal(strict.success, false);
  return {
    stripped: schema.parse(input),
    strict: {
      success: strict.success,
      issues: strict.error.issues.map(({ code, path: issuePath, keys }) => ({
        code,
        path: [...issuePath],
        keys: [...keys],
      })),
    },
  };
}

const input = path.resolve(process.argv[2]);
const library = path.basename(input, ".min.mjs");
const spec = path.join(import.meta.dirname, library);
const out = path.join(process.env.TEST_TMPDIR, "split");
const baseline = await smoke(library, input);
assert.ok(baseline.ok, baseline.error);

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
const verdict = runSplit(flags, spec, input, out);
assert.equal(verdict.status, library === "lodash" ? "rejected" : "accepted", verdict.reason);
assert.equal(verdict.mode, "certified-startup");
assert.equal(verdict.guarantee, "all-outcomes");
let emitted = out;
if (library === "lodash") {
  // Builtin function source is implementation-defined. The reference world
  // cannot supply it; even an exact movement proof must leave no output.
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.cause, "reference-world");
  assert.deepEqual(verdict.referenceAbsentGlobals, lodashAbsent);
  assert.equal(verdict.referenceStringCompilation, true);
  assert.equal(verdict.certificateStartup, undefined);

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
  const preview = runSplit(["--placement-only"], spec, input, emitted);
  assert.equal(preview.status, "accepted", preview.reason);
  assert.equal(preview.mode, "placement-only");
  assert.equal(preview.certificateStartup, undefined);
} else {
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
}

const entry = path.join(emitted, path.basename(input));
const observe = library === "zod" ? observeZodRealm : undefined;
const graph = await entryGraph(entry, { observe });
assert.ok(graph.modules.size > 1, "entry did not load a split");
if (library === "semver") {
  const checkRanges = ({ semver }) => [
    semver.valid("1.0.0-beta.2"),
    semver.maxSatisfying(["1.4.0", "2.0.0"], "^1"),
    semver.subset("^1.2.0", ">=1.0.0"),
    new semver.Range("~1.4").test(new semver.SemVer("1.5.0")),
  ];
  const original = await entryGraph(input);
  const expected = checkRanges(original.api);
  assert.deepEqual(expected, ["1.0.0-beta.2", "1.4.0", true, false]);
  assert.deepEqual(checkRanges(graph.api), expected);
}
if (library === "zod") {
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.referenceErrorRealm, "node");
  assert.equal(verdict.referenceStringCompilation, true);
  assert.deepEqual(verdict.referenceFreshGlobals, freshGlobals);
  assert.deepEqual(verdict.referenceAbsentGlobals, ["navigator"]);

  // Keep registration units in their current owners. The global import_order
  // only sets a priority and can be repaired; pin the derived entry imports
  // to make this nearby core/core-util order change explicit.
  const ownerTarget = (unit) => verdict.moves.find(({ units }) => units.includes(unit))?.target;
  assert.deepEqual([3, 7, 8, 9].map(ownerTarget), [
    "main/index.mjs",
    "main/v4/core/index.mjs",
    "main/v4/core/util.mjs",
    "main/v4/core/util.mjs",
  ]);

  const changedOwners = verdict.moves.map(({ owner }) => owner);
  const core = changedOwners.indexOf("v4/core/core");
  const util = changedOwners.indexOf("v4/core/util");
  assert.ok(core >= 0 && util >= 0, "core and util are entry imports");
  [changedOwners[core], changedOwners[util]] = [changedOwners[util], changedOwners[core]];
  const changedSpec = path.join(process.env.TEST_TMPDIR, "zod-reversed-core-order");
  cpSync(spec, changedSpec, { recursive: true, dereference: true });
  const configPath = path.join(changedSpec, "config.yaml");
  const config = readFileSync(configPath, "utf8");
  const explicitChunkImports = changedOwners.map((owner) => `{ module: ${owner} }`).join(", ");
  writeFileSync(configPath, `${config}\nchunk_imports:\n  main: [${explicitChunkImports}]\n`);
  const changedOutput = path.join(process.env.TEST_TMPDIR, "zod-reversed-core-order-output");
  const changed = runSplit(flags, changedSpec, input, changedOutput);
  assert.equal(changed.status, "rejected");
  assert.match(
    changed.reason,
    /operation 1: move changes executable source order: cannot exchange units 7 and 8; unit 9 may throw ahead of units it follows in the source, including unit 3/
  );
  assert.equal(existsSync(changedOutput), false);

  const original = await entryGraph(input, { observe });
  // Compare plain results across realms without requiring shared prototypes.
  const expected = structuredClone(zodSmoke(original.api));
  assert.deepEqual(expected, [{ name: "sample" }, false]);
  assert.deepEqual(structuredClone(zodSmoke(graph.api)), expected);
  assert.deepEqual(baseline.value, expected);

  const validation = structuredClone(validateTimes(original.api));
  assert.deepEqual(
    validation.safe.issues.map((issue) => issue.path),
    [["name"], ["occurredAt"], ["startedAt"]]
  );
  assert.deepEqual(structuredClone(validateTimes(graph.api)), validation);

  const objectUnknownKeys = structuredClone(validateObjectUnknownKeys(original.api));
  assert.deepEqual(objectUnknownKeys, {
    stripped: { name: "Ada" },
    strict: {
      success: false,
      issues: [{ code: "unrecognized_keys", path: [], keys: ["extra"] }],
    },
  });
  assert.deepEqual(structuredClone(validateObjectUnknownKeys(graph.api)), objectUnknownKeys);
}
// Also exercise ordinary Node ESM, separately from the isolated host promises.
assert.deepEqual(await smoke(library, entry), baseline);
