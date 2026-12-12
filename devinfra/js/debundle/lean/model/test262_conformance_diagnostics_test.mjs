import assert from "node:assert/strict";
import { assertCoreJSResult, harnessError } from "./test262_conformance.mjs";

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
