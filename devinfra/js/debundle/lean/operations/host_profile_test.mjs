import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";
import { ecmascriptPromises, reportedHostPromises } from "./host_promise_expectations.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "host_profile");
const entry = path.join(fixture, "entry.mjs");
const original = observeModule(path.join(fixture, "consumer.mjs"));

function run(flags, operations, expectedExit, source = entry) {
  const out = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "host-profile-")), "out");
  const result = spawnSync(process.env.OPERATIONS, [...flags, source, operations, out], { encoding: "utf8" });
  assert.ifError(result.error);
  assert.equal(result.status, expectedExit, result.stdout + result.stderr);
  return { verdict: JSON.parse(result.stdout), out };
}

function operationsFile(unit, target) {
  const file = path.join(mkdtempSync(path.join(process.env.TEST_TMPDIR, "host-profile-ops-")), "operations.json");
  writeFileSync(file, JSON.stringify([{ source: "entry.mjs", target, units: [unit] }]));
  return file;
}

test("the fixture logs the prologue and reads Math.PI and Math.E", () => {
  assert.deepEqual(original, {
    output: "prologue\n0.2617993877991494 true 1.3591409142295225 1.5707963267948966\n",
    exports: {},
  });
});

for (const [kind, unit, target] of [
  ["const", 1, "angle.mjs"],
  ["var", 3, "half.mjs"],
]) {
  for (const [how, flags, expected] of [
    ["the ecmascript promise", ["--host-promise", "ecmascript"], ecmascriptPromises],
  ]) {
    test(`a ${kind} Math.PI read moves ahead of the prologue only under ${how}`, () => {
      const operations = operationsFile(unit, target);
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
      assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", target].toSorted());
      assert.deepEqual(reportedHostPromises(verdict), expected);
      copyFileSync(path.join(fixture, "consumer.mjs"), path.join(out, "consumer.mjs"));
      assert.deepEqual(observeModule(path.join(out, "consumer.mjs")), original);
    });
  }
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
  const { verdict, out } = run(flags, operationsFile(3, "fresh.mjs"), 1, source);
  assert.match(verdict.reason, /unit 3 may throw ahead/);
  assert.equal(verdict.refusal.scheduleFailure.obligationCode, "structural_initializer_may_throw_ahead");
  assert.equal(existsSync(out), false);
});

test("ecmascript offers no Math.E read", () => {
  const { verdict } = run(["--host-promise", "ecmascript"], operationsFile(2, "e.mjs"), 1);
  assert.match(verdict.reason, /unit 2 may throw ahead of units it follows in the source/);
  assert.deepEqual(reportedHostPromises(verdict), ecmascriptPromises);
});

test("an unanswered typeof is not an undefined reply, and a reply does not supply the binding", () => {
  const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "typeof-guard-"));
  const source = path.join(dir, "entry.mjs");
  const move = operationsFile(0, "guard.mjs");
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
  const move = operationsFile(0, "probe.mjs");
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
for (const present of [false, true]) {
  test(`moving the guard preserves the host probes when x is ${present ? "present" : "absent"}`, async () => {
    const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "host-branch-"));
    const source = path.join(dir, "entry.mjs");
    writeFileSync(source, 'if ("x" in window) throw "present"; export const result = "y" in window;');
    const move = operationsFile(0, "guard.mjs");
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
      globalThis.window = new Proxy(present ? { x: false, y: true } : { y: true }, {
        has(target, key) {
          trace.push(key);
          return Reflect.has(target, key);
        },
      });
      try {
        if (present) {
          await assert.rejects(import(file), (error) => error === "present");
          assert.deepEqual(trace, ["x"]);
        } else {
          assert.equal((await import(file)).result, true);
          assert.deepEqual(trace, ["x", "y"]);
        }
      } finally {
        delete globalThis.window;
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
    const { verdict } = run(flags, operationsFile(1, "angle.mjs"), 1);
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
  const { verdict, out } = run(["--host-promise", "ecmascript"], operationsFile(0, "marker.mjs"), 0, source);
  assert.equal(verdict.reference.end, "normal", JSON.stringify(verdict.reference));
  assert.deepEqual(observeModule(source).exports.result, [2, 2, true]);
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(source));
});
