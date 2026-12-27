import assert from "node:assert/strict";
import { cpSync, readFileSync, writeFileSync } from "node:fs";
import { parse, stringify } from "yaml";
import { observeVmIntrinsics, observeCreate, observeConstructors, measuredSource } from "./node_observations.mjs";
import path from "node:path";
import vm from "node:vm";
import { entryGraph } from "./entry_graph.mjs";
import { runSplit } from "./operations_ladder/replay.mjs";
import { smoke, zodSmoke } from "./smoke.mjs";

const freshGlobals = ["__zod_globalConfig", "__zod_globalRegistry"];
const zodReference = [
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

  // `builtins: [ecmascript]` relates identifier reads to own data properties.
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

function transformItems({ z }) {
  const seen = [];
  const item = z
    .string()
    .trim()
    .min(1)
    .transform((value) => {
      seen.push(value);
      return value.toUpperCase();
    });
  const { safeParse } = z.object({ items: z.array(item) });
  const first = safeParse({ items: [" a "] });
  const bad = safeParse({ items: ["b", "  "] });
  const last = safeParse({ items: [" c "] });
  return {
    first: first.data,
    invalid: bad.error.issues.map(({ path, code }) => [path, code]),
    last: last.data,
    seen,
  };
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

// Run the public locale factories against the same two validation errors.
function localizedIssues({ z }) {
  const email = z.email();
  const short = z.string().min(22);
  const previous = z.config().localeError;
  try {
    return Object.fromEntries(
      Object.entries(z.locales).map(([tag, locale]) => {
        z.config(locale());
        const invalid = [email, short].map((schema) => {
          const result = schema.safeParse("x");
          assert.equal(result.success, false);
          return result.error.issues[0].message;
        });
        return [tag, invalid];
      })
    );
  } finally {
    z.config({ localeError: previous });
  }
}

function roundTripSchema({ z }) {
  const tags = z.registry();
  const name = z.string().min(2).register(tags, { title: "Name" });
  const record = z.object({ name });
  const document = z.toJSONSchema(record, { metadata: tags });
  const restored = z.fromJSONSchema(document);
  return {
    title: document.properties.name.title,
    parsed: restored.parse({ name: "Ada" }),
    short: restored.safeParse({ name: "A" }).success,
    missing: restored.safeParse({}).success,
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
const lodashReference = [
  "--reference-string-compilation",
  ...lodashAbsent.flatMap((key) => ["--reference-absent-global", key]),
];
const equivalence = process.argv.includes("--equivalence-only");
const flags = equivalence ? ["--equivalence-only"] : ({ lodash: lodashReference, zod: zodReference }[library] ?? []);
const started = performance.now();
const verdict = runSplit(flags, spec, input, out, { renames: library !== "zod" });
const splitMs = Math.round(performance.now() - started);
console.log(
  "REAL_SPLIT",
  JSON.stringify({ library, splitMs, status: verdict.status, mode: verdict.mode, reason: verdict.reason })
);
assert.equal(verdict.status, !equivalence && library === "lodash" ? "rejected" : "accepted", verdict.reason);
assert.equal(verdict.mode, equivalence ? "equivalence_only" : "certified_startup");
assert.equal(verdict.guarantee, "all_outcomes");
let emitted = out;
if (equivalence) {
  assert.equal(verdict.certificateStartup, undefined);
} else if (library === "lodash") {
  // Builtin function source is implementation-defined. The reference world
  // cannot supply it; even an exact movement proof must leave no output.
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.cause, "reference_world");
  assert.deepEqual(verdict.referenceAbsentGlobals, lodashAbsent);
  assert.equal(verdict.referenceStringCompilation, true);
  assert.equal(verdict.certificateStartup, undefined);

  // Compare the unmodified entry in an independent realm with no injected values.
  const absent = [...lodashAbsent, "exports", "module", "require"];
  const constructors = observeConstructors(["Map", "Set"]);
  const { api, observations } = await entryGraph(input, {
    observe(context, previous) {
      const root = vm.runInContext("globalThis", context);
      for (const key of absent) {
        assert.ok(!Reflect.has(root, key), key);
        if (key !== "__core-js_shared__")
          assert.equal(vm.runInContext(`"use strict"; typeof ${key}`, context), "undefined", key);
      }
      const base = observeVmIntrinsics(context, previous?.base);
      const create = observeCreate(context, previous?.create);
      const collections = constructors(context, previous?.collections);
      const { native } = base.vm;
      const objectSource = measuredSource(native, "%Object%", native.object);
      const deployment = { ...base.deployment, ...create.deployment, ...collections.deployment, objectSource };
      return { base, create, collections, deployment };
    },
  });
  assert.deepEqual(structuredClone(api.chunk([1, 2, 3], 2)), baseline.value.chunks);
  assert.deepEqual(structuredClone(api.groupBy([1, 2, 3], (n) => n % 2)), baseline.value.groups);

  // A deployment takes global observations from the spec instead of reference flags.
  const isolated = path.join(process.env.TEST_TMPDIR, "isolated");
  cpSync(spec, isolated, { recursive: true, dereference: true });
  const file = path.join(isolated, "config.yaml");
  const config = parse(readFileSync(file, "utf8"));
  config.host.globals = Object.fromEntries(absent.map((key) => [key, "absent"]));
  writeFileSync(file, stringify(config));
  const profile = path.join(isolated, "node.json");
  writeFileSync(profile, JSON.stringify(observations.deployment));
  const measured = runSplit(["--deployment", profile], isolated, input, path.join(process.env.TEST_TMPDIR, "deployed"));
  assert.equal(measured.status, "rejected", measured.reason);
  assert.equal(measured.reference?.end, "stopped", measured.reason);
  assert.equal(
    measured.reference.reason,
    "unimplemented host function %Function.prototype.toString% (receiver object handle)"
  );
  assert.equal(measured.certificateStartup, undefined);

  // Separate placement smoke only. Never use these files as strict output.
  emitted = path.join(process.env.TEST_TMPDIR, "lodash-preview");
  const preview = runSplit(["--placement-only"], spec, input, emitted);
  assert.equal(preview.status, "accepted", preview.reason);
  assert.equal(preview.mode, "placement_only");
  assert.equal(preview.certificateStartup, undefined);
} else {
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
}

const entry = path.join(emitted, path.basename(input));
const observe = library === "zod" ? observeZodRealm : undefined;
const graph = await entryGraph(entry, { observe });
assert.ok(graph.modules.size > 1, "entry did not load a split");
if (library === "acorn") {
  function parseModule({ parse }) {
    const options = { ecmaVersion: 2022, sourceType: "module", locations: true };
    assert.throws(() => parse("export const missing = ;", options), { name: "SyntaxError", pos: 23 });
    const comments = [];
    const source = "// π\r\nexport const π = input?.value ?? 0";
    const program = parse(source, {
      ...options,
      onComment(block, text, start, end, loc) {
        comments.push([block, text, start, end, loc.line, loc.column]);
      },
    });
    const { id, init } = program.body[0].declaration.declarations[0];
    return {
      comments,
      binding: [id.name, id.loc.start.line, id.loc.start.column],
      expression: [init.left.type, init.left.expression.property.name, init.operator, init.right.value],
    };
  }
  const original = await entryGraph(input);
  const parsed = parseModule(original.api);
  assert.deepEqual(parsed, {
    comments: [[false, " π", 0, 4, 1, 0]],
    binding: ["π", 2, 13],
    expression: ["ChainExpression", "value", "??", 0],
  });
  assert.deepEqual(parseModule(graph.api), parsed);
}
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
if (library === "zod" && !equivalence) {
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.referenceErrorRealm, "node");
  assert.equal(verdict.referenceStringCompilation, true);
  assert.deepEqual(verdict.referenceFreshGlobals, freshGlobals);
  assert.deepEqual(verdict.referenceAbsentGlobals, ["navigator"]);
}

if (library === "zod") {
  const original = await entryGraph(input, { observe });
  // Compare plain results across realms without requiring shared prototypes.
  const expected = structuredClone(zodSmoke(original.api));
  assert.deepEqual(expected, [{ name: "sample" }, false, { name: ["invalid_type"] }, { name: ["taken"] }]);
  assert.deepEqual(structuredClone(zodSmoke(graph.api)), expected);
  assert.deepEqual(baseline.value, expected);

  const transformed = structuredClone(transformItems(original.api));
  assert.deepEqual(transformed, {
    first: { items: ["A"] },
    invalid: [[["items", 1], "too_small"]],
    last: { items: ["C"] },
    seen: ["a", "b", "c"],
  });
  assert.deepEqual(structuredClone(transformItems(graph.api)), transformed);

  const locales = localizedIssues(original.api);
  assert.equal(locales.fr[0], "adresse e-mail invalide");
  assert.equal(locales.frCA[0], "adresse courriel invalide");
  assert.deepEqual(locales.kh, locales.km);
  assert.deepEqual(locales.ua, locales.uk);
  assert.deepEqual(localizedIssues(graph.api), locales);

  const roundTrip = structuredClone(roundTripSchema(original.api));
  assert.deepEqual(roundTrip, { title: "Name", parsed: { name: "Ada" }, short: false, missing: false });
  assert.deepEqual(structuredClone(roundTripSchema(graph.api)), roundTrip);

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
console.log(
  "REAL_SPLIT",
  JSON.stringify({ library, loaded: graph.modules.size, smoke: true, preview: emitted !== out })
);
