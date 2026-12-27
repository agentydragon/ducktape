// Usage: node extract_test.mjs spec.html
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { extract } from "./extract.mjs";
import { catalog, leanModule } from "./lean.mjs";
import { compare } from "./reflect.mjs";

const realm = extract(readFileSync(process.argv[2], "utf8"));

// Node 22 (V8 12.4) against ECMAScript 2025. The global object's host-defined properties (§ 19) are not compared.
const NODE_LACKS_ES2025 = [
  "global.Float16Array: missing",
  "%Float16Array%: unreachable",
  "%Float16Array.prototype%: unreachable",
  "%Math%.f16round: missing",
  "%Math.f16round%: unreachable",
  "%DataView.prototype%.getFloat16: missing",
  "%DataView.prototype.getFloat16%: unreachable",
  "%DataView.prototype%.setFloat16: missing",
  "%DataView.prototype.setFloat16%: unreachable",
  "%RegExp%.escape: missing",
  "%RegExp.escape%: unreachable",
  "%Promise%.try: missing",
  "%Promise.try%: unreachable",
];
/** § 27.1.6: "never directly accessible to ECMAScript code". */
const INACCESSIBLE = [
  "%AsyncFromSyncIteratorPrototype%: unreachable",
  "%AsyncFromSyncIteratorPrototype.next%: unreachable",
  "%AsyncFromSyncIteratorPrototype.return%: unreachable",
  "%AsyncFromSyncIteratorPrototype.throw%: unreachable",
];
/** Later proposals and V8 extensions (§ 17.1 allows additional properties). */
const NODE_EXTENDS = [
  "%Symbol%.dispose",
  "%Symbol%.asyncDispose",
  "%Error%.captureStackTrace",
  "%Error%.prepareStackTrace",
  "%Error%.stackTraceLimit",
  "%Array%.fromAsync",
  "%JSON%.rawJSON",
  "%JSON%.isRawJSON",
  ...["input", "$_", "lastMatch", "$&", "lastParen", "$+", "leftContext", "$`", "rightContext", "$'"].map(
    (k) => `%RegExp%.${k}`
  ),
  ...[1, 2, 3, 4, 5, 6, 7, 8, 9].map((n) => `%RegExp%.$${n}`),
].map((p) => `${p}: not in the spec`);
/** V8 makes `WeakRef.prototype.constructor` writable (§ 26.1.3.1 says not). */
const NODE_DEVIATES = ["%WeakRef.prototype%.constructor: writable true"];

test("Node's realm differs from the spec's only where known", () => {
  const problems = compare(realm).filter((p) => !/^global\.[^:]*: not in the spec$/.test(p));
  assert.deepEqual(problems.sort(), [...NODE_LACKS_ES2025, ...INACCESSIBLE, ...NODE_EXTENDS, ...NODE_DEVIATES].sort());
});

test("the Lean generator rejects unresolved intrinsic references before emission", () => {
  const malformed = structuredClone(realm);
  malformed.objects[0].proto = "%MissingIntrinsic%";
  assert.throws(
    () => leanModule(malformed),
    /generated intrinsic reference "%MissingIntrinsic%" from .* has no table row/
  );
});

test("the intrinsic catalog emits closed IDs and rejects duplicate rows", () => {
  const generated = catalog(realm);
  assert.match(generated, /inductive IntrinsicId where/);
  assert.match(generated, /def handle : IntrinsicId/);
  assert.match(generated, /def ofHandle\? \(name : String\) : Option IntrinsicId/);
  assert.ok(generated.includes("«%StringIteratorPrototype%»"));

  const duplicate = structuredClone(realm);
  duplicate.objects.push(structuredClone(duplicate.objects[0]));
  assert.throws(() => catalog(duplicate), /generated intrinsic IDs must be unique/);
});
