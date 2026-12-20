import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { inventory, runTest262Conformance } from "./test262_conformance.mjs";

const query = (...args) => JSON.parse(execFileSync(process.env.TEST262_QUERY, args, { encoding: "utf8" }));
const rows = query();
const required = rows.filter(({ expect }) => expect === "pass");
// Preserve the reviewed baseline while allowing additional suites and cases.
assert(new Set(required.map(({ suite }) => suite)).size >= 7);
assert(required.length >= 59);
assert.deepEqual(query("--prefix", "test/unselected/"), []);
assert.throws(() => inventory("missing_suite"), /unknown Test262 suite/);

const get = query("--suite", "test262_proxy_get_test");
const proxy = query("--prefix", "test/built-ins/Proxy/");
const namesakes = proxy.filter(({ id }) => id.endsWith("/call-parameters.js"));
assert.deepEqual(namesakes.map(({ suite }) => suite).sort(), ["test262_proxy_get_test", "test262_proxy_set_test"]);

// The same basename from a sibling directory used to pass argument validation.
const root = path.dirname(path.dirname(process.env.TEST262_STA));
const files = get.map(({ id }) => path.join(root, id));
const swapped = files.map((file) => file.replace("/get/call-parameters.js", "/set/call-parameters.js"));
for (const changed of [swapped, files.slice(1), [...files, files[0]]]) {
  assert.throws(
    () => runTest262Conformance("test262_proxy_get_test", changed),
    /harness error: case argument validation/
  );
}

// A parser refusal, a mismatch or newly supported execution must fail this check.
const controls = query("--suite", "test262_inventory_test");
assert.equal(controls.length, 2);
assert.throws(() => runTest262Conformance("test262_inventory_test", process.argv.slice(2)), AggregateError);
const results = path.join(process.env.TEST_UNDECLARED_OUTPUTS_DIR, "test262.jsonl");
const reports = readFileSync(results, "utf8")
  .trim()
  .split("\n")
  .map((row) => JSON.parse(row));
assert.equal(reports.length, controls.length);
for (const row of controls) {
  assert.equal(row.expect, "unsupported");
  const observed = reports.find(({ id }) => id === row.id);
  assert.equal(observed.suite, row.suite);
  assert.equal(observed.outcome, "unsupported");
  assert.equal(observed.result.end, "unknown");
  assert.equal(observed.result.world, "");
}
const control = controls.find(({ id }) => id.startsWith("test/built-ins/Proxy/"));
const report = reports.find(({ id }) => id === control.id);
assert.match(report.result.detail, /property of an engine error/);
const lexical = reports.find(({ id }) => id.endsWith("/optional-catch-binding-lexical.js"));
assert.equal(lexical.result.detail, "unsupported host reference y");

// The query can join a partial run without mistaking intent for an observation.
const partial = query("--results", results, "--prefix", "test/built-ins/Proxy/");
assert.equal(partial.length, proxy.length);
const observed = partial.find(({ id }) => id === control.id).observed;
assert.equal(observed.outcome, "unsupported");
assert.deepEqual(observed.result, report.result);
assert(partial.filter(({ expect }) => expect === "pass").every((row) => row.observed === null));
const drift = path.join(process.env.TEST_TMPDIR, "drift.jsonl");
function imported(...reports) {
  writeFileSync(drift, reports.map((row) => JSON.stringify(row)).join("\n"));
  return inventory(undefined, drift).find(({ id }) => id === control.id).observed;
}
assert.throws(() => imported({ ...report, suite: "test262_proxy_set_test" }), /unexpected Test262 result/);
assert.throws(() => imported(report, report), /duplicate Test262 result/);
assert.throws(() => imported(null), /invalid Test262 record/);

// Import reclassifies the raw ending, even if the producer claimed a mismatch or a pass.
const { id, suite } = control;
const normal = { ...report.result, end: "normal", detail: "", pendingJobs: 0 };
for (const [end, detail, pendingJobs, outcome] of [
  ["fuel", "", null, "execution budget"],
  ["violated", "binding changed", null, "violated premise"],
  ["throw", "string:unexpected", 0, "genuine mismatch"],
  ["unknown", "missing input", 0, "unsupported"],
]) {
  const result = { ...normal, end, detail, pendingJobs };
  const row = { id, suite, result, outcome, error: outcome };
  assert.equal(imported(row).outcome, outcome);
  assert.throws(() => imported({ id, suite, result, outcome: "pass" }), /inconsistent Test262 outcome/);
  if (outcome !== "genuine mismatch") {
    assert.throws(() => imported({ ...row, outcome: "genuine mismatch" }), /inconsistent Test262 outcome/);
  }
}

// Import checks evidence independently of the control's expected outcome.
const pass = { id, suite, outcome: "pass", result: normal };
assert.equal(imported(pass).outcome, "pass");
for (const result of [null, { end: "normal", world: "" }, { ...normal, pendingJobs: 1 }, { ...normal, order: [] }]) {
  assert.throws(() => imported({ ...pass, result }), /inconsistent Test262 outcome/);
}
assert.throws(() => imported({ ...pass, result: undefined }), /missing CoreJS reply/);
assert.throws(() => imported({ ...pass, error: "failed" }), /invalid Test262 diagnostic/);
const broken = { id, suite, outcome: "harness error", error: "missing input" };
assert.equal(imported(broken).outcome, "harness error");
assert.throws(() => imported({ ...broken, error: true }), /invalid Test262 diagnostic/);
