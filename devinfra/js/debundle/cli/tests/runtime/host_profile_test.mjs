import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { pathToFileURL } from "node:url";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { ecmascriptPromises, reportedHostPromises } from "../../host_promise_expectations.mjs";

const angleLeaf = { target: "angle.mjs", importOrder: [], imports: { "entry.mjs": ["angle.mjs"] } };
const eLeaf = { target: "e.mjs", importOrder: [], imports: { "entry.mjs": ["e.mjs"] } };
const freshLeaf = { target: "fresh.mjs", importOrder: [], imports: { "entry.mjs": ["fresh.mjs"] } };
const guardLeaf = { target: "guard.mjs", importOrder: [], imports: { "entry.mjs": ["guard.mjs"] } };
const halfLeaf = { target: "half.mjs", importOrder: [], imports: { "entry.mjs": ["half.mjs"] } };
const markerLeaf = { target: "marker.mjs", importOrder: [], imports: { "entry.mjs": ["marker.mjs"] } };
const probeLeaf = { target: "probe.mjs", importOrder: [], imports: { "entry.mjs": ["probe.mjs"] } };
const rootLeaf = { target: "root.mjs", importOrder: [], imports: { "entry.mjs": ["root.mjs"] } };
const valueLeaf = { target: "value.mjs", importOrder: [], imports: { "entry.mjs": ["value.mjs"] } };

const fixture = path.join(import.meta.dirname, "../../fixtures", "host_profile");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));

function run(flags, operations, expectedExit, source = entry) {
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "host-profile-")), "out");
  const result = spawnSync(process.env.DEBUNDLE, [...flags, source, operations, out], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return { verdict: JSON.parse(result.stdout), out };
}

function operationsFile(unit, layout) {
  const file = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "host-profile-ops-")), "operations.json");
  writeFileSync(file, JSON.stringify([{ source: "entry.mjs", units: [unit], ...layout }]));
  return file;
}

test("the fixture logs the prologue and reads Math.PI and Math.E", () => {
  assert.deepEqual(original, {
    output: "prologue\n0.2617993877991494 true 1.3591409142295225 1.5707963267948966\n",
    exports: {},
  });
});

for (const [kind, unit, layout] of [
  ["const", 1, angleLeaf],
  ["var", 3, halfLeaf],
]) {
  for (const [how, flags, expected] of [
    ["the ecmascript promise", ["--host-promise", "ecmascript"], ecmascriptPromises],
  ]) {
    test(`a ${kind} Math.PI read moves ahead of the prologue only under ${how}`, () => {
      const operations = operationsFile(unit, layout);
      // The read may throw where earlier code replaced the global `Math`, suppressing the prologue's output.
      const refused = run([], operations, 1);
      assert.match(
        refused.verdict.reason,
        new RegExp(`unit ${unit} may throw ahead of units it follows in the source`)
      );
      assert.equal(refused.verdict.refusal.scheduleFailure.obligationCode, "structural_initializer_may_throw_ahead");
      assert.equal(refused.verdict.refusal.scheduleFailure.pivotUnit, unit);
      assert.equal(refused.verdict.hostPromises, undefined);
      assert.equal(existsSync(refused.out), false);

      const { verdict, out } = run(["--placement-only", ...flags], operations, 0);
      assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", layout.target].toSorted());
      assert.deepEqual(reportedHostPromises(verdict), expected);
      copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
      assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
    });
  }
}

const prologue = '!(function () { console.log("prologue"); })();';

function initializerSource(initializer) {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "closed-expression-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, `${prologue}\nvar value = ${initializer};\nexport { value };`);
  return source;
}

for (const initializer of ["Math.PI * 2", "2 * Math.PI", "(Math.PI + 1) / (2 * Math.PI)", '"angle " + -Math.PI / 2']) {
  test(`${initializer} moves ahead of the prologue only with its promise`, () => {
    const source = initializerSource(initializer);
    const operations = operationsFile(1, valueLeaf);
    const refused = run([], operations, 1, source);
    assert.equal(refused.verdict.refusal.scheduleFailure.obligationCode, "structural_initializer_may_throw_ahead");
    assert.equal(existsSync(refused.out), false);

    const { verdict, out } = run(["--placement-only", "--host-promise", "ecmascript"], operations, 0, source);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "value.mjs"]);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(source));
  });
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
    const flags = ["--placement-only", "--host-promise", "ecmascript"];
    const { verdict, out } = run(flags, operationsFile(1, valueLeaf), 1, source);
    assert.equal(verdict.refusal.scheduleFailure.obligationCode, "structural_initializer_may_throw_ahead");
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
  const flags = ["--host-promise", "ecmascript"];
  const { verdict, out } = run(flags, operationsFile(3, freshLeaf), 1, source);
  assert.match(verdict.reason, /unit 3 may throw ahead/);
  assert.equal(verdict.refusal.scheduleFailure.obligationCode, "structural_initializer_may_throw_ahead");
  assert.equal(existsSync(out), false);
});

test("ecmascript offers no Math.E read", () => {
  const { verdict } = run(["--host-promise", "ecmascript"], operationsFile(2, eLeaf), 1);
  assert.match(verdict.reason, /unit 2 may throw ahead of units it follows in the source/);
  assert.deepEqual(reportedHostPromises(verdict), ecmascriptPromises);
});

test("an unanswered typeof is not an undefined reply, and a reply does not supply the binding", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "typeof-guard-"));
  const source = path.join(dir, "entry.mjs");
  const move = operationsFile(0, guardLeaf);
  const premise = ["--host-promise", "typeof-undefined:deploymentFlag"];
  const guard = 'const kind = typeof deploymentFlag; export const result = kind === "undefined" ? ';
  writeFileSync(source, guard + '"fallback" : typeof loaderHook;');

  const unknown = run([], move, 1, source);
  assert.equal(unknown.verdict.reference.end, "stopped");
  assert.equal(unknown.verdict.reference.cause, "reference-world");
  assert.equal(unknown.verdict.reference.unansweredHostRef, undefined);
  assert.match(unknown.verdict.reference.reason, /typeof deploymentFlag/);
  assert.equal(existsSync(unknown.out), false);

  // The fallback needs no answer for loaderHook.
  const { verdict, out } = run(premise, move, 0, source);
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
  const read = run(premise, move, 1, source);
  assert.equal(read.verdict.reference.end, "stopped");
  assert.equal(read.verdict.reference.cause, "reference-world");
  assert.deepEqual(read.verdict.reference.unansweredHostRef, { kind: "binding", name: "deploymentFlag" });
  assert.match(read.verdict.reference.reason, /unsupported host reference deploymentFlag/);
  assert.equal(existsSync(read.out), false);
});

test("moving a typeof initializer preserves the distinction between a name and a member read", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "typeof-member-"));
  const source = path.join(dir, "entry.mjs");
  const move = operationsFile(0, probeLeaf);
  const premise = ["--host-promise", "typeof-undefined:optionalService"];
  const program = (operand) =>
    `const result = typeof ${operand} === "undefined" ? 7 : optionalService.value; export { result };`;
  writeFileSync(source, program("optionalService"));
  const { verdict, out } = run(premise, move, 0, source);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "probe.mjs"]);
  for (const file of [source, path.join(out, "entry.mjs")]) {
    assert.equal(observeModule(file).exports.result, 7);
  }

  // Moving the property access inside typeof forces the global read before the test.
  writeFileSync(source, program("optionalService.value"));
  assert.equal(observeModule(source).error, "ReferenceError");
  const denied = run(premise, move, 1, source);
  assert.equal(denied.verdict.reference.end, "stopped");
  assert.equal(denied.verdict.reference.cause, "reference-world");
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
    const move = operationsFile(0, guardLeaf);
    const strict = run([], move, 1, source);
    assert.equal(strict.verdict.guarantee, "all-outcomes");
    assert.equal(strict.verdict.reference.end, "stopped");
    assert.match(strict.verdict.reason, /unsupported host reference window/);
    assert.equal(existsSync(strict.out), false);

    // Only use the preview to exercise the emitted JavaScript in Node.
    const { verdict, out } = run(["--placement-only"], move, 0, source);
    assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "guard.mjs"]);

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

for (const [name, flags, reason] of [
  ["an unknown host promise", ["--host-promise", "Math.E"], /unknown host promise `Math.E`/],
  [
    "a promise given twice",
    ["--host-promise", "ecmascript", "--host-promise", "ecmascript"],
    /host promise `ecmascript` is given twice \(already given\)/,
  ],
  // A fact `ecmascript` implies is not a promise of its own.
  ["an implied fact", ["--host-promise", "unreplaced-Math"], /unknown host promise `unreplaced-Math`/],
]) {
  test(`${name} is refused`, () => {
    const { verdict } = run(flags, operationsFile(1, angleLeaf), 1);
    assert.match(verdict.reason, reason);
  });
}

test("the inherited and global Array constructors dispatch identically", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "array-identity-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(
    source,
    "const marker = 1; export const result = [Array(2).length, [].constructor(2).length, [].constructor === Array];"
  );
  const { verdict, out } = run(["--host-promise", "ecmascript"], operationsFile(0, markerLeaf), 0, source);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.deepEqual(observeModule(source).exports.result, [2, 2, true]);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(source));
});

const bareGlobal = [
  "--host-promise",
  "ecmascript",
  "--host-promise",
  "ecmascript-global",
  "--reference-string-compilation",
];
const property = "global-property-undefined:optionalService";

test("an isolated global property needs its own observation, independent of typeof and the binding", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "global-property-"));
  const source = path.join(dir, "entry.mjs");
  const move = operationsFile(0, probeLeaf);
  const owner = 'const root = Function("return this")();';
  writeFileSync(
    source,
    owner + " Object.prototype.unrelated = 7; export const result = root.optionalService === undefined;"
  );
  for (const flags of [
    [],
    ["--host-promise", "typeof-undefined:optionalService"],
    ["--host-promise", "global-property-undefined:other"],
  ]) {
    const { verdict, out } = run([...bareGlobal, ...flags], move, 1, source);
    assert.deepEqual(verdict.reference.unansweredHostRef, {
      kind: "property",
      receiver: "globalThis",
      key: "optionalService",
    });
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  }
  const flags = [...bareGlobal, "--host-promise", property];
  const { verdict, out } = run(flags, move, 0, source);
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  assert.ok(verdict.hostPromises.some(({ id, impliedBy }) => id === property && impliedBy === null));
  for (const file of [source, path.join(out, "entry.mjs")]) {
    assert.deepEqual(observeModule(file).exports, { result: true });
  }
  writeFileSync(source, owner + " export const result = optionalService;");
  assert.equal(observeModule(source).error, "ReferenceError");
  const denied = run(flags, move, 1, source);
  assert.deepEqual(denied.verdict.reference.unansweredHostRef, { kind: "binding", name: "optionalService" });
  assert.equal(existsSync(denied.out), false);
});

test("a property read promise cannot answer presence checks or authorize global writes", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "global-presence-"));
  const source = path.join(dir, "entry.mjs");
  for (const [body, expected, reason] of [
    ['export const result = "optionalService" in root;', false, "unclassified host in optionalService in globalThis"],
    [
      "root.optionalService = 7; export const result = root.optionalService;",
      7,
      "a property of host value globalThis is written",
    ],
  ]) {
    writeFileSync(source, `const root = globalThis; ${body}`);
    assert.deepEqual(observeModule(source).exports, { result: expected });
    const { verdict, out } = run([...bareGlobal, "--host-promise", property], operationsFile(0, rootLeaf), 1, source);
    assert.equal(verdict.reference.reason, reason);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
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
    const { verdict, out } = run([...bareGlobal, "--host-promise", property], operationsFile(0, rootLeaf), 1, source);
    assert.equal(verdict.reference.cause, "promise-violated");
    assert.equal(verdict.reference.reason, property);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(existsSync(out), false);
  }
});

test("a global observation requires the isolated profile and cannot contradict its known properties", () => {
  for (const [flags, reason] of [
    [["--host-promise", property], /requires --host-promise ecmascript-global/],
    [["--host-promise", "ecmascript-global"], /requires --host-promise ecmascript/],
    [["--reference-string-compilation"], /requires --host-promise ecmascript-global/],
    [[...bareGlobal, "--reference-string-compilation"], /only once/],
    [[...bareGlobal, "--host-promise", "window-startup"], /contradicts/],
    [["--host-promise", "window-startup", ...bareGlobal], /contradicts/],
    [[...bareGlobal, "--host-promise", "global-property-undefined:BigInt"], /reference constructor/],
    [[...bareGlobal, "--host-promise", "global-property-undefined:TypeError"], /reference constructor/],
    [[...bareGlobal, "--host-promise", "typeof-undefined:globalThis"], /contradicts/],
    [[...bareGlobal, "--host-promise", "global-property-undefined:toString"], /inherited Object.prototype property/],
    [[...bareGlobal, "--host-promise", "global-property-undefined:Symbol"], /contradicts .*ecmascript-global/],
    [[...bareGlobal, "--host-promise", "global-property-undefined:Infinity"], /immutable global property/],
  ]) {
    const { verdict, out } = run(flags, operationsFile(0, probeLeaf), 1);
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
  const { verdict, out } = run([...bareGlobal, "--host-promise", property], operationsFile(0, rootLeaf), 1, source);
  assert.equal(verdict.reference.cause, "promise-violated");
  assert.equal(verdict.reference.reason, property);
  assert.equal(verdict.certificateStartup, undefined);
  assert.equal(existsSync(out), false);
});

test("an unknown method can move into an imported leaf without a startup witness", async () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "opaque-method-"));
  const source = path.join(dir, "entry.mjs");
  const move = operationsFile(0, probeLeaf);
  writeFileSync(source, "const result = document.fooBar(123); export const answer = result;");
  assert.equal(existsSync(run([], move, 1, source).out), false);
  const { verdict, out } = run(["--equivalence-only"], move, 0, source);
  assert.equal(verdict.mode, "equivalence-only");
  assert.equal(verdict.agreement, "all-budget-runs");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference, undefined);
  assert.equal(verdict.referenceFuel, undefined);
  assert.equal(verdict.certificateStartup, undefined);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "probe.mjs"]);

  const saved = Object.getOwnPropertyDescriptor(globalThis, "document");
  try {
    for (const raises of [false, true]) {
      // Fresh paths also reload the imported leaf.
      const split = raises ? run(["--equivalence-only"], move, 0, source).out : out;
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
  const unsafe = run(["--equivalence-only"], operationsFile(1, probeLeaf), 1, source);
  assert.equal(existsSync(unsafe.out), false);
});

// The second statement fails or calls an unknown function, and the constant
// moves ahead of it. After a failure only surviving code can tell.
for (const [name, failure] of [
  ["a throw", "throw 17"],
  ["an unknown call", "document.fooBar(1)"],
  ["a built-in patch", "if (!Array.prototype.at) Array.prototype.at = function () {}; document.fooBar(1)"],
]) {
  test(`equivalence lets an unreachable constant cross ${name}`, () => {
    const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "unreachable-"));
    const source = path.join(dir, "entry.mjs");
    writeFileSync(source, `function start() { ${failure}; } start(); const hidden = true;`);
    const { verdict } = run(["--equivalence-only"], operationsFile(2, probeLeaf), 0, source);
    assert.equal(verdict.guarantee, "up-to-stop");
    assert.equal(verdict.agreement, "observable-runs");
  });
}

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
    const { out } = run(["--equivalence-only"], operationsFile(2, probeLeaf), 1, source);
    assert.equal(existsSync(out), false);
  });
}

test("equivalence reports the final layout after a weaker intermediate one", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "weak-proof-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, "throw 17; const hidden = true;");
  const move = operationsFile(1, probeLeaf);
  assert.equal(run(["--equivalence-only"], move, 0, source).verdict.guarantee, "up-to-stop");

  // Move the throw into an earlier dependency too, restoring the exact
  // source order.
  writeFileSync(
    move,
    JSON.stringify([
      { source: "entry.mjs", units: [1], ...probeLeaf },
      {
        source: "entry.mjs",
        units: [0],
        target: "stop.mjs",
        importOrder: [],
        imports: { "entry.mjs": ["stop.mjs", "probe.mjs"] },
      },
    ])
  );
  const restored = run(["--equivalence-only"], move, 0, source);
  assert.deepEqual(
    restored.verdict.guarantees.map((g) => g.level),
    ["up-to-stop", "all-outcomes"]
  );
});

test("equivalence preserves a thrown startup value", async () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "throws-"));
  const source = path.join(dir, "entry.mjs");
  writeFileSync(source, "const value = 17; throw value;");
  const move = operationsFile(0, probeLeaf);
  const { out } = run(["--equivalence-only"], move, 0, source);
  for (const file of [source, path.join(out, "entry.mjs")]) {
    await assert.rejects(import(pathToFileURL(file).href), (error) => error === 17);
  }
  for (const flags of [
    ["--placement-only", "--equivalence-only"],
    ["--equivalence-only", "--placement-only"],
    ["--equivalence-only", "--host-promise", "ecmascript-global"], // needs `ecmascript`
    ["--equivalence-only", "--keep-going"],
  ]) {
    assert.equal(existsSync(run(flags, move, 1, source).out), false);
  }
});
