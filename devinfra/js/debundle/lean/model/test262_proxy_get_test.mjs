import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";

const expected = [
  "call-parameters.js",
  "return-is-abrupt.js",
  "return-trap-result.js",
  "trap-is-undefined-no-property.js",
  "trap-is-undefined-receiver.js",
].sort();
const files = process.argv.slice(2);
assert.deepEqual(files.map((file) => path.basename(file).replace(/\.txt$/, "")).sort(), expected);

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

const tmpdir = process.env.TEST_TMPDIR;
assert.ok(tmpdir, "missing TEST_TMPDIR");
for (const file of files) {
  const source = readFileSync(file, "utf8");
  for (const directive of ["", '"use strict";']) {
    vm.runInNewContext(`${directive}\n${harness}\n${source}`, {}, { filename: file });
  }
  const name = path.basename(file).replace(/\.txt$/, "");
  const input = path.join(tmpdir, `test262-${name}`);
  writeFileSync(input, `"use strict";\n${harness}\n${source}`);
  const program = JSON.parse(
    execFileSync(process.env.TEST262_PROXY_GET_NATIVE_JS, ["parse", input], { encoding: "utf8" })
  );
  const ast = path.join(tmpdir, `${path.basename(input)}.jsonl`);
  writeFileSync(ast, `${JSON.stringify(program)}\n`);
  const result = JSON.parse(execFileSync(process.env.TEST262_PROXY_GET_COREJS, ["--ast", ast], { encoding: "utf8" }));
  assert.equal(result.end, "normal", `${file}: CoreJS ended ${result.end}: ${result.detail}`);
  assert.equal(result.world, "", `${file}: CoreJS made an unrecorded host call`);
}
