import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import { observeModule } from "../TestSupport/observe_module.mjs";

export const dependencyCases = [
  {
    fixture: "full_dependency",
    flags: [],
    mode: "certified-startup",
    frontend: "DEBUNDLE_LEAN_JS_FRONTEND",
    // The reference world has no console. Observe the result through the export.
    output: "",
  },
  {
    fixture: "stand_in",
    flags: ["--placement-only"],
    mode: "placement-only",
    frontend: "DEBUNDLE_LEAN_STAND_IN_FRONTEND",
    output: "total 18\n",
  },
];

export function checkDependencySplit({ mode, output }, input, out, verdict) {
  assert.equal(verdict.status, "accepted");
  assert.equal(verdict.mode, mode);
  assert.deepEqual(verdict.modules.toSorted(), ["dependency.mjs", "entry.mjs", "scale.mjs"]);
  assert.deepEqual(readFileSync(path.join(out, "dependency.mjs")), readFileSync(path.join(input, "dependency.mjs")));
  const original = observeModule(path.join(input, "entry.mjs"));
  assert.deepEqual(original, { output, exports: { result: "total 18" } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
}
