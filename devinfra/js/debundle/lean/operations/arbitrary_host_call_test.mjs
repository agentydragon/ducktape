import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

const fixture = path.join(import.meta.dirname, "fixtures", "arbitrary_host_call");
const host = path.join(fixture, "host.mjs");

function split(name, flags = [], extra = []) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "arbitrary-host-call-"));
  const source = path.join(fixture, name);
  const operations = path.join(root, "operations.json");
  const out = path.join(root, "out");
  writeFileSync(operations, JSON.stringify([{ source: name, target: "state.mjs", units: [0, 1, 2, 3] }, ...extra]));
  const run = spawnSync(process.env.OPERATIONS, [...flags, source, operations, out], { encoding: "utf8" });
  assert.ifError(run.error);
  assert.ok(run.status === 0 || run.status === 1, run.stdout + run.stderr);
  return { status: run.status, verdict: JSON.parse(run.stdout), out };
}

test("a moved direct host-call initializer keeps its receiver, return value and live callback", () => {
  const expected = new Map([
    ["entry.mjs", { output: "registered 1\nfinished 9\n", exports: { observed: 8, callbackValue: 9 } }],
    ["changed_suffix.mjs", { output: "registered 1\nfinished 9\n", exports: { observed: 12, callbackValue: 9 } }],
  ]);
  for (const [name, observation] of expected) {
    const source = path.join(fixture, name);
    assert.deepEqual(observeModule(source, host), observation);

    // This Node control executes printed JS. Placement-only carries no startup
    // certificate, even when the printed behavior matches both inputs.
    const preview = split(name, ["--placement-only"]);
    assert.equal(preview.status, 0, JSON.stringify(preview.verdict));
    assert.equal(preview.verdict.mode, "placement-only");
    assert.equal(preview.verdict.physicalSyntaxReadback, undefined);
    assert.equal(preview.verdict.certificateStartup, undefined);
    assert.equal(preview.verdict.orderedLinkedReadback, true);
    assert.equal(preview.verdict.status, "accepted");
    const structural = split(name, ["--linked-physical-context", "--reference-budget-ms", "0"]);
    assert.equal(structural.status, 0, JSON.stringify(structural.verdict));
    assert.equal(structural.verdict.mode, "linked-physical-context");
    assert.equal(structural.verdict.orderedLinkedReadback, true);
    assert.equal(structural.verdict.physicalSyntaxReadback.status, "verified");
    assert.equal(structural.verdict.physicalSyntaxReadback.authoredNames, 0);
    assert.equal(structural.verdict.physicalSyntaxReadback.emittedModules, structural.verdict.modules.length);
    assert.equal(structural.verdict.reference, undefined);
    assert.equal(structural.verdict.certificateStartup, undefined);
    assert.deepEqual(observeModule(path.join(structural.out, name), host), observation);
    const printedEntry = readFileSync(path.join(preview.out, name), "utf8");
    const printedWorker = readFileSync(path.join(preview.out, "state.mjs"), "utf8");
    assert.match(printedEntry, /from "\.\/state\.mjs"/);
    assert.doesNotMatch(printedEntry, /answer\s*=\s*register\(read\)/);
    assert.match(printedWorker, /answer\s*=\s*register\(read\)/);
    assert.deepEqual(observeModule(path.join(preview.out, name), host), observation);
  }
});

test("ordinary certified startup currently refuses an arbitrary host call before publication", () => {
  const stops = [];
  for (const name of ["entry.mjs", "changed_suffix.mjs"]) {
    const { status, verdict, out } = split(name);
    assert.equal(status, 1, JSON.stringify(verdict));
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.mode, "certified-startup");
    assert.equal(existsSync(out), false);
    assert.equal(verdict.reference.end, "stopped");
    assert.equal(verdict.physicalSyntaxReadback, undefined);
    assert.equal(verdict.certificateStartup, undefined);
    assert.equal(verdict.orderedLinkedReadback, undefined);
    stops.push(verdict.reference);
  }
  // The suffix differs only after the stopped prefix. Node distinguishes the
  // returned-value use; this is not a checker rejection of mutated output.
  assert.equal(stops[0].ordinal, stops[1].ordinal);
  assert.equal(stops[0].cause, stops[1].cause);
});

test("replay-free publication accepts a rename under the shared display and reports native naming on request", async () => {
  const rename = [{ op: "rename", module: "state.mjs", binding: "read", to: "inspect" }];
  const shown = split("entry.mjs", ["--placement-only"], rename);
  assert.equal(shown.status, 0, JSON.stringify(shown.verdict));
  async function callback(file) {
    let observation;
    globalThis.runtimeHost = {
      register(fn) {
        observation = [fn.name, Function.prototype.toString.call(fn)];
        return fn();
      },
      finish() {},
    };
    await import(file);
    return observation;
  }
  const [originalName, text] = await callback(path.join(fixture, "entry.mjs"));
  assert.equal(originalName, "read");
  assert.deepEqual(await callback(path.join(shown.out, "entry.mjs")), ["inspect", text]);
  const structural = split("entry.mjs", ["--linked-physical-context"], rename);
  assert.equal(structural.status, 0, JSON.stringify(structural.verdict));
  assert.equal(structural.verdict.mode, "linked-physical-context");
  assert.equal(structural.verdict.physicalSyntaxReadback.status, "verified");
  assert.equal(structural.verdict.physicalSyntaxReadback.authoredNames, 1);
  assert.equal(structural.verdict.certificateStartup, undefined);
  // The theorem compares both programs under one display. Natively the host sees the new name.
  assert.deepEqual(await callback(path.join(structural.out, "entry.mjs")), ["inspect", text]);
  const strict = split("entry.mjs", ["--linked-physical-context", "--require-callable-source"], rename);
  assert.equal(strict.status, 1, JSON.stringify(strict.verdict));
  assert.equal(strict.verdict.physicalSyntaxReadback.status, "verified");
  assert.match(strict.verdict.reason, /entry.mjs.*unit 2 in state.mjs.*callable naming context changed/);
  assert.equal(existsSync(strict.out), false);
});

test("callable source readback reports independent callable changes across units", () => {
  const rename = (binding, to) => ({ op: "rename", module: "state.mjs", binding, to });
  const strict = split(
    "entry.mjs",
    ["--linked-physical-context", "--require-callable-source"],
    [rename("register", "attach"), rename("read", "inspect"), rename("state", "data")]
  );
  assert.equal(strict.status, 1, JSON.stringify(strict.verdict));
  const reasons = strict.verdict.reason.split("\n");
  const has = (unit, message) => reasons.some((line) => line.includes(`unit ${unit} in state.mjs): ${message}`));
  assert.ok(has(0, "callable source text changed"), strict.verdict.reason);
  assert.ok(has(2, "callable source text changed"), strict.verdict.reason);
  assert.ok(has(2, "callable naming context changed"), strict.verdict.reason);
  assert.equal(existsSync(strict.out), false);
});
