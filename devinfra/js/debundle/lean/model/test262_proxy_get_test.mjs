import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { dump } from "../frontend/parser.mjs";

// These upstream cases use assert.sameValue and assert.throws. The strict variant runs
// under CoreJS's module semantics. None observes script globals or top-level this.
const harness = `
function Test262Error() {}
const assert = {
  sameValue(left, right, message) {
    if (left === right ? left !== 0 || 1 / left === 1 / right : left !== left && right !== right) return;
    throw message;
  },
  throws(expected, thunk) {
    try {
      thunk();
    } catch (error) {
      if (error !== null && typeof error === "object" && error.constructor === expected) return;
      throw error;
    }
    throw "expected an exception";
  }
};`;

for (const file of process.argv.slice(2)) {
  const body = readFileSync(file, "utf8");
  for (const directive of ["", '"use strict";']) {
    vm.runInNewContext(directive + harness + body, {}, { filename: file });
  }
  const program = dump('"use strict";' + harness + body, { includeOpaqueCaptures: true });
  const input = path.join(process.env.TEST_TMPDIR, "program.jsonl");
  writeFileSync(input, JSON.stringify(program) + "\n");
  const result = JSON.parse(execFileSync(process.env.COREJS, ["--ast", input], { encoding: "utf8" }));
  assert.equal(result.end, "normal", `${file}: ${result.end}: ${result.detail}`);
  assert.equal(result.world, "", file);
}
