import assert from "node:assert/strict";
import { readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { assertCoreJSResult, harness, harnessError, runJsonTool } from "./test262_conformance.mjs";

const file = "selected-case.js";

assert.doesNotThrow(() => assertCoreJSResult(file, { end: "normal", world: "" }));
assert.throws(
  () => assertCoreJSResult(file, { end: "unknown", detail: "model: unsupported Proxy method", world: "" }),
  /selected-case\.js: unsupported: CoreJS stopped: model: unsupported Proxy method/
);
assert.throws(
  () => assertCoreJSResult(file, { end: "normal", detail: "", world: "fetch" }),
  /selected-case\.js: unsupported: CoreJS made an unrecorded host call: fetch/
);
assert.throws(
  () => assertCoreJSResult(file, { end: "throw", detail: "Test262 assertion failed", world: "" }),
  /selected-case\.js: genuine mismatch: Node controls passed, but CoreJS ended throw: Test262 assertion failed/
);
assert.throws(() => {
  throw harnessError(file, "Node strict reference control", new ReferenceError("assert is missing"));
}, /selected-case\.js: harness error: Node strict reference control failed: ReferenceError: assert is missing/);

// Compare the subset shim to the pinned Test262 harness in independent realms.
const reference = process.argv
  .slice(2)
  .map((file) => readFileSync(file, "utf8"))
  .join("\n");
for (const setup of [reference, harness]) {
  const check = (source) => vm.runInNewContext(setup + "\n" + source);
  check("assert(true); assert.throws(TypeError, () => { throw new TypeError(); });");
  for (const bad of [
    "assert(1);",
    "assert.throws(Error, () => { throw new TypeError(); });",
    "assert.throws(TypeError, null);",
    "assert.throws(Error, () => {});",
  ])
    assert.throws(() => check(bad), bad);
}

// Only a parser rejection is a feature boundary. Other failures are broken controls.
const parse = (args, executable = process.env.TEST262_NATIVE_JS) =>
  runJsonTool(file, "Lean parser", executable, args, { parser: true });
const input = path.join(process.env.TEST_TMPDIR, "invalid.js");
assert.throws(() => parse(["parse", input]), /harness error/);
writeFileSync(input, "const x = ;");
assert.throws(() => parse(["parse", input]), /unsupported: Lean parser rejected/);
assert.throws(() => parse([]), /harness error/);
for (const script of [
  "process.exit(1)",
  "process.exit(70)",
  "process.kill(process.pid, 'SIGTERM')",
  "console.log('not JSON')",
])
  assert.throws(() => parse(["-e", script], process.execPath), /harness error/);
