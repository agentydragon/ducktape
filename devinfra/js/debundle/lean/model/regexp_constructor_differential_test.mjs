import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const source = String.raw`[\u0300-\u036f\ufe20-\ufe2f\u20d0-\u20ff]`;
const fields = [
  "source",
  "flags",
  "hasIndices",
  "global",
  "ignoreCase",
  "multiline",
  "dotAll",
  "unicode",
  "unicodeSets",
  "sticky",
  "lastIndex",
];
const observe = (regexp) => fields.map((field) => String(regexp[field]));
const node = [
  ...observe(RegExp(source, "g")),
  ...observe(new RegExp("[a-z]", "g")),
  ...observe(RegExp("^[A-Z][a-z]*$")),
];
const model = execFileSync(process.env.REGEXP_CONSTRUCTOR_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model.slice(0, node.length), node);
assert.deepEqual(model.slice(node.length), ["unknown", "unknown", "unknown"]);

assert.throws(() => RegExp(String.raw`[\u036f-\u0300]`, "g"), SyntaxError);
assert.throws(() => new RegExp(String.raw`[\u0300-\u036f`, "g"), SyntaxError);
assert.doesNotThrow(() => new RegExp("[a-z]", "gi"));

// The editor's bidi check stops at the first excluded unit. That unit can
// itself satisfy the required class when the two ranges overlap.
const inputs = ["", "123", "123א", "Aא", "אA", "🙂א", "Z", "AZ", "XYZ", "YX"];
for (const pattern of ["^[^A-Za-z]*[א-ת]", "^[^A-Z]*[X-Z]"]) {
  const regexp = new RegExp(pattern);
  const modeled = execFileSync(process.env.REGEXP_CONSTRUCTOR_TEST, [pattern, ...inputs], { encoding: "utf8" })
    .trimEnd()
    .split("\n");
  assert.deepEqual(
    modeled,
    inputs.map((text) => String(regexp.test(text))),
    pattern
  );
}
