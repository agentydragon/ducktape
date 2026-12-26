// The checker drops every host promise at the first statement it cannot
// follow. It must say so, and name the statement.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { test } from "node:test";
import { movedLeaf, stageMove, standardBuiltins } from "../../check_move.mjs";

const patch = "Array.prototype.toString = function () { return ''; };";

// Move the first statement of `rows`, which keeps the order.
function check(rows, { promise = standardBuiltins, units = [0], status = 0 } = {}) {
  const source = rows.join("\n");
  const { entry, operation, out } = stageMove(source, units, movedLeaf);
  const run = spawnSync(process.env.DEBUNDLE, ["--equivalence-only", ...promise, entry, operation, out], {
    encoding: "utf8",
  });
  assert.equal(run.status, status, run.stdout + run.stderr);
  const { warnings } = JSON.parse(run.stdout);
  const streamed = run.stderr
    .split("\n")
    .filter((line) => line.startsWith("{"))
    .map((line) => JSON.parse(line))
    .filter(({ event, kind }) => event === "finding" && kind === "warning");
  assert.deepEqual(
    streamed.map(({ claims }) => claims),
    warnings ?? []
  );
  return { source, warnings: (warnings ?? []).filter(({ kind }) => kind === "host-promises-dropped") };
}

function onlyWarning(rows, unit, options) {
  const { source, warnings } = check(rows, options);
  assert.equal(warnings.length, 1);
  const [warning] = warnings;
  assert.equal(warning.kind, "host-promises-dropped");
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

test("a refused split warns too", () => {
  onlyWarning([patch, "const a = Math.PI;", "const b = Math.PI * 2;", "export { a, b };"], 0, {
    units: [0, 2],
    status: 1,
  });
});

for (const [name, rows, options] of [
  ["no promise is given", ["const a = 1;", patch, "export const b = 2;"], { promise: [] }],
  ["nothing runs after the patch", ["const a = Math.PI;", "const b = a;", patch]],
  ["only the program's own objects change", ["const a = { x: 1 };", "a.x = 2;", "export const b = a.x;"]],
]) {
  test(`no warning when ${name}`, () => assert.deepEqual(check(rows, options).warnings, []));
}
