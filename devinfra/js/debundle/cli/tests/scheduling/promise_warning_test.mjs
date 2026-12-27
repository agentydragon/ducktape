// The checker drops every host promise at the first statement it cannot
// follow. It must say so, and name the statement.
import assert from "node:assert/strict";
import { test } from "node:test";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

const patch = "Array.prototype.toString = function () { return ''; };";
const ecmascript = { builtins: ["ecmascript"] };

function check(rows, { bindings = ["a"], sourceMatches = [], host = ecmascript, expectedExit = 0 } = {}) {
  const source = rows.join("\n");
  const { result, verdict } = runSelectorSpec({
    source,
    owners: [{ name: "moved", bindings, sourceMatches }],
    host,
    mode: "equivalence_only",
    expectedExit,
  });
  const warnings = verdict.warnings ?? [];
  const streamed = result.stderr
    .split("\n")
    .filter((line) => line.startsWith("{"))
    .map((line) => JSON.parse(line))
    .filter(({ event, kind }) => event === "finding" && kind === "warning");
  assert.deepEqual(
    streamed.map(({ claims }) => claims),
    warnings
  );
  return { source, warnings: warnings.filter(({ kind }) => kind === "host_promises_dropped") };
}

function onlyWarning(rows, unit, options) {
  const { source, warnings } = check(rows, options);
  assert.equal(warnings.length, 1);
  const [warning] = warnings;
  assert.equal(warning.kind, "host_promises_dropped");
  assert.equal(warning.unit, unit);
  assert.equal(source.slice(...warning.range), rows[unit]);
  return warning;
}

test("an assignment to a built-in's property is named", () => {
  const { reason } = onlyWarning(["const a = Math.PI;", patch, "export const b = Math.PI;"], 1);
  assert.match(reason, /`Array\.prototype\.toString`/);
});

test("Object.defineProperty is named", () => {
  const define = 'Object.defineProperty(Array.prototype, "toString", { value: 1 });';
  const { reason } = onlyWarning(["const a = Math.PI;", define, "export const b = 2;"], 1);
  assert.match(reason, /`Array\.prototype\.toString`/);
});

test("an unknown call may hide a patch", () => {
  onlyWarning(["const a = 1;", "external();", "export const b = 2;"], 1);
});

test("a refused selector layout warns too", () => {
  onlyWarning([patch, "const a = Math.PI;", "const b = Math.PI * 2;", "export { a, b };"], 0, {
    bindings: ["b"],
    sourceMatches: [{ match: patch, claimStatement: true }],
    expectedExit: 1,
  });
});

for (const [name, rows, options] of [
  ["no promise is given", ["const a = 1;", patch, "export const b = 2;"], { host: null }],
  ["nothing runs after the patch", ["const a = Math.PI;", "const b = a;", patch]],
  ["only the program's own objects change", ["const a = { x: 1 };", "a.x = 2;", "export const b = a.x;"]],
]) {
  test(`no warning when ${name}`, () => assert.deepEqual(check(rows, options).warnings, []));
}
