import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";

const harness = `
function Test262Error() {}
function assert(condition, message) {
  if (condition) return;
  throw message;
}
assert.sameValue = function(left, right, message) {
  if (left === right ? left !== 0 || 1 / left === 1 / right : left !== left && right !== right) return;
  throw message;
};
assert.throws = function(expected, thunk) {
  try {
    thunk();
  } catch (error) {
    if (error instanceof expected) return;
    throw error;
  }
  throw "expected an exception";
};`;

export function runTest262Conformance(expectedFiles) {
  const files = process.argv.slice(2);
  assert.deepEqual(files.map((file) => path.basename(file)).sort(), [...expectedFiles].sort());

  const tmpdir = process.env.TEST_TMPDIR;
  assert.ok(tmpdir, "missing TEST_TMPDIR");
  for (const file of files) {
    const source = readFileSync(file, "utf8");
    for (const directive of ["", '"use strict";']) {
      vm.runInNewContext(`${directive}\n${harness}\n${source}`, {}, { filename: file });
    }
    const input = path.join(tmpdir, `test262-${path.basename(file)}`);
    writeFileSync(input, `"use strict";\n${harness}\n${source}`);
    const program = JSON.parse(execFileSync(process.env.TEST262_NATIVE_JS, ["parse", input], { encoding: "utf8" }));
    const ast = path.join(tmpdir, `${path.basename(input)}.jsonl`);
    writeFileSync(ast, `${JSON.stringify(program)}\n`);
    const result = JSON.parse(execFileSync(process.env.TEST262_COREJS, ["--ast", ast], { encoding: "utf8" }));
    assert.equal(result.end, "normal", `${file}: CoreJS ended ${result.end}: ${result.detail}`);
    assert.equal(result.world, "", `${file}: CoreJS made an unrecorded host call`);
  }
}
