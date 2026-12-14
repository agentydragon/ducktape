import { runTest262Conformance } from "./test262_conformance.mjs";

runTest262Conformance([
  "15.2.3.13-2-21.js",
  "15.2.3.12-2-a-1.js",
  "15.2.3.12-2-c-1.js",
  "15.2.3.12-3-28.js",
  "15.2.3.11-4-3.js",
  "15.2.3.10-3-22.js",
  "15.2.3.10-3-24.js",
  "object-seal-o-is-an-array-object.js",
  "object-seal-the-extension-of-o-is-prevented-already.js",
  "return-boolean.js",
  "always-return-true-from-ordinary-object.js",
]);
