import assert from "node:assert/strict";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runDebundle } from "../../check_move.mjs";
import { stageExistingSelectorSpec } from "./spec_helpers.mjs";

const tmp = process.env.TEST_TMPDIR;
function write(name, source) {
  const file = path.join(tmp, name);
  writeFileSync(file, source);
  return file;
}

const parent = "let Parent = class { constructor(helper) { this.helper = helper; } };";
const child = `const Child = class extends Parent {
  constructor(helper) { super(helper); }
  compute() { return Object.assign({}, this.helper, { value: Math.random() }); }
};`;
const replace = "function replaceParent() { Parent = 0; }";
const call = "replaceParent();";
const probe = `
class Leaf extends Child {}
const helper = {};
const instance = new Leaf(helper);
export const forwarded = instance.helper === helper;
if (!forwarded || typeof instance.compute !== "function" || instance.compute !== Child.prototype.compute) throw 0;`;

// Neither defining the class nor forwarding to super should run the method.
const host = write(
  "host.mjs",
  `
  for (const name of ["Math", "Object"]) {
    Object.defineProperty(globalThis, name, { get() { throw new Error("eager " + name); } });
  }
`
);

function move(name, entry, members, status, imports = []) {
  const staged = stageExistingSelectorSpec(entry, [{ id: "classes", members, imports }], {
    flags: ["--placement-only"],
  });
  const out = staged.out;
  const run = runDebundle(staged.args);
  assert.equal(run.status, status, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.status, status === 0 ? "accepted" : "rejected", run.stdout);
  assert.equal(existsSync(out), status === 0);
  if (status === 1) assert.equal(verdict.refusal.operation, 1);
  return { ...verdict, out };
}

// Leaf forwards implicitly and Child calls super explicitly. Both must
// reach the original constructor even after the Parent binding changes.
const late = write("late.mjs", [parent, replace, child, call, probe].join("\n"));
const split = move("split", late, ["Parent", "replaceParent", "Child"], 0);
assert.deepEqual(split.modules.toSorted(), ["late.mjs", "main/classes.mjs"]);
assert.equal(split.reference.end, "normal");
for (const file of [late, path.join(split.out, "late.mjs")]) {
  assert.deepEqual(observeModule(file, host), { output: "", exports: { forwarded: true } });
}

// With a direct write, the move would leave an assignment to an import.
const direct = write("direct.mjs", [parent, "Parent = 0;", child].join("\n"));
const throws = { output: "", error: "TypeError" };
assert.deepEqual(observeModule(direct), throws);
assert.match(
  move("direct", direct, ["Parent", "Child"], 1).reason,
  /unit 1 would introduce an assignment to imported binding Parent/
);

// The writer travels with Parent, so the call is legal. Advancing Child
// across the call would turn this TypeError into the successful case above.
const early = write("early.mjs", [parent, replace, call, child, probe].join("\n"));
const ordered = move("ordered", early, ["Parent", "replaceParent"], 0);
assert.deepEqual(ordered.modules.toSorted(), ["early.mjs", "main/classes.mjs"]);
assert.equal(ordered.reference.cause, "engine_error");
assert.equal(ordered.reference.ordinal, 3);
for (const file of [early, path.join(ordered.out, "early.mjs")]) {
  assert.deepEqual(observeModule(file, host), throws);
}
const refused = move("advanced", early, ["Parent", "replaceParent", "Child"], 1);
assert.ok(refused.refusal.scheduleFailure, refused.reason);
