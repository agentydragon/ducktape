import { runTest262Conformance } from "./test262_conformance.mjs";

runTest262Conformance([
  "call-parameters.js",
  "return-is-abrupt.js",
  "return-true-target-property-is-not-writable.js",
  "trap-is-undefined.js",
]);
