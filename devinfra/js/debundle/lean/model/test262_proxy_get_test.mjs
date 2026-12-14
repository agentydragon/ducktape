import { runTest262Conformance } from "./test262_conformance.mjs";

runTest262Conformance([
  "call-parameters.js",
  "return-is-abrupt.js",
  "return-trap-result.js",
  "trap-is-undefined-no-property.js",
  "trap-is-undefined-receiver.js",
]);
