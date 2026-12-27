import assert from "node:assert/strict";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { ecmascriptPromises, reportedHostPromises } from "../../host_promise_expectations.mjs";
import { debundle, runDebundle } from "../../check_move.mjs";
import { binding, sourceMatch, specArgs, stageSpec } from "./selector_spec.mjs";

const standardBuiltins = { builtins: ["ecmascript"] };
const pageBuiltins = { builtins: ["ecmascript", "window"] };

const fixture = path.join(import.meta.dirname, "../../fixtures", "host_profile");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));

function run({ flags = [], host, selectors, expectedExit, source = entry, owner = "probe" }) {
  const spec = stageSpec(readFileSync(source, "utf8"), selectors, { owner, host });
  const verdict = debundle(specArgs(spec, flags), expectedExit);
  return { verdict, out: spec.out, entry: spec.entry };
}

test("the fixture logs the prologue and reads Math.PI and Math.E", () => {
  assert.deepEqual(original, {
    output: "prologue\n0.2617993877991494 true 1.3591409142295225 1.5707963267948966\n",
    exports: {},
  });
});

const prologue = '!(function () { console.log("prologue"); })();';

function initializerSource(initializer) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "closed-expression-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, `${prologue}\nvar value = ${initializer};\nexport { value };`);
  return source;
}

for (const [reason, initializer] of [
  ["an unpromised right operand", "Math.PI * Math.E"],
  ["a function operand that needs ToPrimitive", "2 * Math.min"],
  ["an object operand whose conversion runs code", "2 * { valueOf() { throw 1; } }"],
  ["a Number mixed with a BigInt", "Math.PI * 1n"],
  ["a symbol operand", 'Symbol.for("angle") * 2'],
  ["a comparison of host identities", "Math.min === Symbol.for"],
]) {
  test(`${reason} keeps ${initializer} behind the prologue`, () => {
    const source = initializerSource(initializer);
    const { out } = run({
      flags: ["--placement-only"],
      host: standardBuiltins,
      selectors: [binding("value")],
      expectedExit: 1,
      source,
      owner: "value",
    });
    assert.equal(existsSync(out), false);
  });
}

test("a fresh Math lookup cannot move ahead of a call that replaces the global", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "global-refresh-"));
  const source = path.join(dir, "entry.mjs");
  const lookup = "const fresh = Math;";
  const program = `
    const saved = Math;
    function replace() { globalThis.Math = { PI: 7 }; }
    replace();
    ${lookup}
    export const result = [saved.PI, fresh.PI, saved === fresh];
  `;
  writeFileSync(source, program);
  assert.deepEqual(observeModule(source).exports.result, [Math.PI, 7, false]);
  const early = path.join(dir, "early.mjs");
  writeFileSync(early, lookup + program.replace(lookup, ""));
  assert.deepEqual(observeModule(early).exports.result, [Math.PI, Math.PI, true]);
  const { verdict, out } = run({
    host: standardBuiltins,
    selectors: [binding("fresh")],
    expectedExit: 1,
    source,
    owner: "fresh",
  });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.equal(existsSync(out), false);

  // Check the reference run too. Only the saved receiver has the intrinsic constant.
  writeFileSync(source, program + "if (saved.PI !== 3.141592653589793 || Math.PI !== 7 || saved === fresh) throw 1;");
  const safe = run({ host: standardBuiltins, selectors: [binding("saved")], expectedExit: 0, source, owner: "saved" });
  assert.equal(safe.verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(observeModule(path.join(safe.out, "entry.mjs")).exports.result, [Math.PI, 7, false]);
});

test("ecmascript offers no Math.E read", () => {
  const { verdict } = run({ host: standardBuiltins, selectors: [binding("E")], expectedExit: 1, owner: "e" });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
  assert.deepEqual(reportedHostPromises(verdict), ecmascriptPromises);
});

test("an unanswered typeof is not an undefined reply, and a reply does not supply the binding", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "typeof-guard-"));
  const source = path.join(dir, "entry.mjs");
  const selectors = [binding("kind")];
  const premise = { globals: { deploymentFlag: "absent" } };
  const guard = 'const kind = typeof deploymentFlag; export const result = kind === "undefined" ? ';
  writeFileSync(source, guard + '"fallback" : typeof loaderHook;');

  const unknown = run({ selectors, expectedExit: 1, source, owner: "guard" });
  assert.equal(unknown.verdict.reference.end, "stopped");
  assert.equal(unknown.verdict.reference.cause, "reference_world");
  assert.equal(unknown.verdict.reference.unansweredHostRef, undefined);
  assert.match(unknown.verdict.reference.reason, /typeof deploymentFlag/);
  assert.equal(existsSync(unknown.out), false);

  // The fallback needs no answer for loaderHook.
  const { verdict, out } = run({ host: premise, selectors, expectedExit: 0, source, owner: "guard" });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.equal(verdict.reference.unansweredHostRef, undefined);
  const defined = path.join(dir, "defined.mjs");
  writeFileSync(defined, "globalThis.deploymentFlag = undefined;");
  for (const file of [source, path.join(out, "entry.mjs")]) {
    assert.equal(observeModule(file).exports.result, "fallback");
    assert.equal(observeModule(file, defined).exports.result, "fallback");
  }

  // Same typeof, different value reads: only the absent name throws.
  writeFileSync(source, guard + "deploymentFlag === undefined : typeof loaderHook;");
  assert.equal(observeModule(source).error, "ReferenceError");
  assert.equal(observeModule(source, defined).exports.result, true);
  const read = run({ host: premise, selectors, expectedExit: 1, source, owner: "guard" });
  assert.equal(read.verdict.reference.end, "stopped");
  assert.equal(read.verdict.reference.cause, "reference_world");
  assert.deepEqual(read.verdict.reference.unansweredHostRef, { kind: "binding", name: "deploymentFlag" });
  assert.match(read.verdict.reference.reason, /unsupported host reference deploymentFlag/);
  assert.equal(existsSync(read.out), false);
});

test("moving a typeof initializer preserves the distinction between a name and a member read", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "typeof-member-"));
  const source = path.join(dir, "entry.mjs");
  const selectors = [binding("result")];
  const premise = { globals: { optionalService: "absent" } };
  const program = (operand) =>
    `const result = typeof ${operand} === "undefined" ? 7 : optionalService.value; export { result };`;
  writeFileSync(source, program("optionalService"));
  const { verdict, out } = run({ host: premise, selectors, expectedExit: 0, source });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/probe.mjs"]);
  for (const file of [source, path.join(out, "entry.mjs")]) {
    assert.equal(observeModule(file).exports.result, 7);
  }

  // Moving the property access inside typeof forces the global read before the test.
  writeFileSync(source, program("optionalService.value"));
  assert.equal(observeModule(source).error, "ReferenceError");
  const denied = run({ host: premise, selectors, expectedExit: 1, source });
  assert.equal(denied.verdict.reference.end, "stopped");
  assert.equal(denied.verdict.reference.cause, "reference_world");
  assert.equal(denied.verdict.reference.ordinal, 0);
  assert.match(denied.verdict.reference.reason, /unsupported host reference optionalService/);
  assert.equal(existsSync(denied.out), false);
});

// Native counterpart of MoveTest.testHostBranch. Give each reply fresh module URLs.
for (const [present, reply] of [
  [true, undefined],
  [false, false],
  [false, true],
]) {
  const scenario = present ? "x throws before y" : `x is absent and y is ${reply}`;
  test(`moving the guard preserves the host probes when ${scenario}`, async () => {
    const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "host-branch-"));
    const source = path.join(dir, "entry.mjs");
    writeFileSync(source, 'if ("x" in window) throw "present"; export const result = "y" in window;');
    const selectors = [sourceMatch('if ("x" in window) throw "present";')];
    const strict = run({ selectors, expectedExit: 1, source, owner: "guard" });
    assert.equal(strict.verdict.guarantee, "all_outcomes");
    assert.equal(strict.verdict.reference.end, "stopped");
    assert.match(strict.verdict.reason, /unsupported host reference window/);
    assert.equal(existsSync(strict.out), false);

    // Only use the preview to exercise the emitted JavaScript in Node.
    const { verdict, out } = run({ flags: ["--placement-only"], selectors, expectedExit: 0, source, owner: "guard" });
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/guard.mjs"]);

    for (const file of [source, path.join(out, "entry.mjs")]) {
      const trace = [];
      const saved = Object.getOwnPropertyDescriptor(globalThis, "window");
      const proxy = new Proxy(present ? { x: false } : reply ? { y: false } : {}, {
        has(target, key) {
          trace.push(key);
          if (present && key === "y") assert.fail("the guard should have thrown before y");
          return Reflect.has(target, key);
        },
      });
      Object.defineProperty(globalThis, "window", {
        configurable: true,
        get() {
          trace.push("window");
          return proxy;
        },
      });
      try {
        if (present) {
          await assert.rejects(import(file), (error) => error === "present");
          assert.deepEqual(trace, ["window", "x"]);
        } else {
          assert.equal((await import(file)).result, reply);
          assert.deepEqual(trace, ["window", "x", "window", "y"]);
        }
      } finally {
        if (saved) Object.defineProperty(globalThis, "window", saved);
        else delete globalThis.window;
      }
    }
  });
}

test("the inherited and global Array constructors dispatch identically", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "array-identity-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(
    source,
    "const marker = 1; export const result = [Array(2).length, [].constructor(2).length, [].constructor === Array];"
  );
  const { verdict, out } = run({
    host: standardBuiltins,
    selectors: [binding("marker")],
    expectedExit: 0,
    source,
    owner: "marker",
  });
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.deepEqual(observeModule(source).exports.result, [2, 2, true]);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(source));
});

const compile = "--reference-string-compilation";
const bareGlobal = { host: standardBuiltins, flags: [compile] };
const absentGlobal = (name) => ({
  host: { builtins: ["ecmascript"], globals: { [name]: "absent" } },
  flags: [compile],
});
const absentService = absentGlobal("optionalService");
const property = "global_property_undefined:optionalService";

test("an isolated global property needs its own observation, which does not supply the binding", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "global-property-"));
  const source = path.join(dir, "entry.mjs");
  const owner = 'const root = Function("return this")();';
  writeFileSync(
    source,
    owner + " Object.prototype.unrelated = 7; export const result = root.optionalService === undefined;"
  );
  for (const options of [bareGlobal, absentGlobal("other")]) {
    const { verdict, out } = run({ ...options, selectors: [binding("root")], expectedExit: 1, source });
    assert.deepEqual(verdict.reference.unansweredHostRef, {
      kind: "property",
      receiver: "globalThis",
      key: "optionalService",
    });
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  }
  const { verdict, out } = run({ ...absentService, selectors: [binding("root")], expectedExit: 0, source });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.ok(verdict.hostPromises.some(({ id, impliedBy }) => id === property && impliedBy === null));
  for (const file of [source, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file).exports, { result: true });
  }
  writeFileSync(source, owner + " export const result = optionalService;");
  assert.equal(observeModule(source).error, "ReferenceError");
  const denied = run({ ...absentService, selectors: [binding("root")], expectedExit: 1, source });
  assert.deepEqual(denied.verdict.reference.unansweredHostRef, { kind: "binding", name: "optionalService" });
  assert.equal(existsSync(denied.out), false);
});

test("a property read promise cannot answer presence checks or authorize global writes", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "global-presence-"));
  const source = path.join(dir, "entry.mjs");
  for (const [body, expected, reason] of [
    ['export const result = "optionalService" in root;', false, "unsupported host in optionalService in globalThis"],
    [
      "root.optionalService = 7; export const result = root.optionalService;",
      7,
      "a property of host value globalThis is written",
    ],
    // A missing host reply must stop startup, even inside a catch-all.
    [
      "let caught = false; try { root.optionalService = () => 7; } catch { caught = true; } export const result = caught;",
      false,
      "an object is written to a property of host value globalThis",
    ],
  ]) {
    writeFileSync(source, `const root = globalThis; ${body}`);
    assert.deepEqual(observeModule(source).exports, { result: expected });
    const { verdict, out } = run({
      ...absentService,
      selectors: [binding("root")],
      expectedExit: 1,
      source,
      owner: "root",
    });
    assert.equal(verdict.reference.reason, reason);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  }
});

test("catching a throw after a completed host write preserves the replacement", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "write-then-throw-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(
    source,
    `
    const root = globalThis;
    const saved = Array;
    const replacement = () => 7;
    let observed;
    try {
      root.Array = replacement;
      throw replacement;
    } catch (error) {
      if (error !== Array) throw 1;
      observed = Array;
    }
    root.Array = saved;
    if (observed !== replacement || Array !== saved) throw 2;
    export const result = observed();
  `
  );
  const { verdict, out } = run({ host: standardBuiltins, selectors: [binding("root")], expectedExit: 0, source });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  for (const file of [source, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file).exports, { result: 7 });
  }
});

test("installing an inherited value or getter invalidates the global observation", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "inherited-global-"));
  const source = path.join(dir, "entry.mjs");
  for (const setup of [
    "Object.prototype.optionalService = 7;",
    'Object.defineProperty(Object.prototype, "optionalService", { get() { return 7; } });',
  ]) {
    writeFileSync(source, `const root = globalThis; ${setup} export const result = root.optionalService;`);
    assert.deepEqual(observeModule(source).exports, { result: 7 });
    const { verdict, out } = run({
      ...absentService,
      selectors: [binding("root")],
      expectedExit: 1,
      source,
      owner: "root",
    });
    assert.equal(verdict.reference.cause, "model");
    assert.equal(
      verdict.reference.reason,
      `unsupported inherited global lookup after Object.prototype write: ${property}`
    );
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  }
});

test("string compilation needs the built-ins of a bare global object", () => {
  for (const [options, reason] of [
    [{ flags: [compile] }, /requires `builtins: \[ecmascript\]`/],
    [{ flags: [compile], host: pageBuiltins }, /requires `builtins: \[ecmascript\]`/],
    [{ flags: [compile, compile], host: standardBuiltins }, /only once/],
  ]) {
    const { verdict, out } = run({ ...options, selectors: [sourceMatch(prologue)], expectedExit: 1 });
    assert.match(verdict.reason, reason);
    assert.equal(verdict.reference, undefined);
    assert.equal(existsSync(out), false);
  }
});

test("an inherited getter installed inside a call invalidates even a temporary observation", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "global-temporary-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(
    source,
    `
    const root = globalThis;
    function read(proto) {
      const alias = proto;
      Object.defineProperty(alias, "optionalService", { configurable: true, get() { return 7; } });
      const result = root.optionalService;
      delete alias.optionalService;
      return result;
    }
    export const result = read(Object.prototype);
  `
  );
  assert.deepEqual(observeModule(source).exports, { result: 7 });
  const { verdict, out } = run({
    ...absentService,
    selectors: [binding("root")],
    expectedExit: 1,
    source,
    owner: "root",
  });
  assert.equal(verdict.reference.cause, "model");
  assert.equal(
    verdict.reference.reason,
    `unsupported inherited global lookup after Object.prototype write: ${property}`
  );
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

test("an unknown method can move into an imported leaf without a startup witness", async () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "opaque-method-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, "const result = document.fooBar(123); export const answer = result;");
  const selectors = [binding("result")];
  assert.equal(existsSync(run({ selectors, expectedExit: 1, source }).out), false);
  const { verdict, out } = run({ flags: ["--equivalence-only"], selectors, expectedExit: 0, source });
  assert.equal(verdict.mode, "equivalence_only");
  assert.equal(verdict.guarantee, "all_outcomes");
  assert.equal(verdict.reference, undefined);
  assert.equal(verdict.referenceFuel, undefined);
  assert.equal(verdict.certificateStartup, undefined);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "main/probe.mjs"]);

  const saved = Object.getOwnPropertyDescriptor(globalThis, "document");
  try {
    for (const raises of [false, true]) {
      // Fresh paths also reload the imported leaf.
      const split = raises ? run({ flags: ["--equivalence-only"], selectors, expectedExit: 0, source }).out : out;
      const token = {};
      for (const file of [source, path.join(split, "entry.mjs")]) {
        const trace = [];
        const receiver = {
          get fooBar() {
            trace.push("get");
            return function (value) {
              assert.equal(this, receiver);
              trace.push(value);
              if (raises) throw token;
              return token;
            };
          },
        };
        Object.defineProperty(globalThis, "document", { configurable: true, value: receiver });
        const loaded = import(pathToFileURL(file).href + "?raises=" + raises);
        if (raises) await assert.rejects(loaded, (error) => error === token);
        else assert.equal((await loaded).answer, token);
        assert.deepEqual(trace, ["get", 123]);
      }
    }
  } finally {
    if (saved) Object.defineProperty(globalThis, "document", saved);
    else delete globalThis.document;
  }

  writeFileSync(source, "document.first(); const result = document.fooBar(123); export const answer = result;");
  const unsafe = run({ flags: ["--equivalence-only"], selectors: [binding("result")], expectedExit: 1, source });
  assert.equal(existsSync(unsafe.out), false);
});

for (const [name, statement] of [
  ["a method on a prototype", "Array.prototype.peek = () => hidden; throw 17;"],
  ["a global callback", "globalThis.peek = () => hidden; throw 17;"],
  ["a queued job", "queueMicrotask(() => hidden); throw 17;"],
  ["a promise reaction", "Promise.resolve().then(() => hidden); throw 17;"],
  ["the thrown value", "throw { peek: () => hidden };"],
  ["an argument given to the host", "document.fooBar(() => hidden);"],
]) {
  test(`equivalence keeps a constant behind a failure when ${name} can read it`, () => {
    const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "reachable-"));
    const source = path.join(dir, "entry.mjs");
    writeFileSync(source, `function start() { ${statement} } start(); const hidden = true;`);
    const { out } = run({ flags: ["--equivalence-only"], selectors: [binding("hidden")], expectedExit: 1, source });
    assert.equal(existsSync(out), false);
  });
}

test("equivalence preserves a thrown startup value", async () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "throws-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, "const value = 17; throw value;");
  const selectors = [binding("value")];
  const { out } = run({ flags: ["--equivalence-only"], selectors, expectedExit: 0, source });
  for (const file of [source, path.join(out, "entry.mjs")]) {
    await assert.rejects(import(pathToFileURL(file).href), (error) => error === 17);
  }
  for (const flags of [
    ["--placement-only", "--equivalence-only"],
    ["--equivalence-only", "--placement-only"],
  ]) {
    assert.equal(existsSync(run({ flags, selectors, expectedExit: 1, source }).out), false);
  }
});

test("equivalence refusals name the conflicting option in both reports", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "equivalence-flags-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, "const value = 17; export const answer = value;");
  const selectors = [binding("value")];
  const flags = ["--equivalence-only"];
  const spec = stageSpec(readFileSync(source, "utf8"), selectors, { owner: "value", host: standardBuiltins });
  runDebundle(specArgs(spec, flags));
  for (const [conflict, ...args] of [["--reference-error-realm", "node"], ["--reference-string-compilation"]]) {
    const out = path.join(dir, "refused");
    const result = runDebundle(specArgs(spec, [...flags, conflict, ...args], out));
    assert.equal(result.status, 1);
    assert.equal(existsSync(out), false);
    const verdict = JSON.parse(result.stdout);
    assert.equal(verdict.status, "rejected");
    assert.ok(verdict.reason.includes(conflict), verdict.reason);
    const finding = result.stderr
      .trim()
      .split("\n")
      .map((line) => JSON.parse(line))
      .find((row) => row.kind === "refusal");
    assert.equal(finding.claims.reason, verdict.reason);
  }
});
