import { runTest262Conformance } from "./test262_conformance.mjs";

runTest262Conformance([
  "boolean-trap-result-is-false-boolean-return-false.js",
  "boolean-trap-result-is-false-undefined-return-false.js",
  "call-parameters.js",
  "return-is-abrupt.js",
  "return-true-target-property-is-not-writable.js",
  "trap-is-undefined.js",
]);
