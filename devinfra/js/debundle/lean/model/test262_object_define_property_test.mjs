import { runTest262Conformance } from "./test262_conformance.mjs";

runTest262Conformance([
  ...Array.from({ length: 19 }, (_, i) => `15.2.3.6-3-${i + 1}.js`),
  "property-description-must-be-an-object-not-bigint.js",
  "property-description-must-be-an-object-not-symbol.js",
  "15.2.3.6-4-14.js",
  "15.2.3.6-4-15.js",
  "15.2.3.6-4-19.js",
  "15.2.3.6-4-21.js",
]);
