import assert from "node:assert/strict";
import { indexConstructs } from "./refusal_constructs.mjs";

const source = `const label = "π😀";
export const first = source.value, second = { value: new Example() };
let unset;
observe(first);
export { label };`;
const constructs = indexConstructs(source);
function at(text) {
  const start = source.indexOf(text);
  assert.notEqual(start, -1);
  return constructs.get(`${start}:${start + text.length}`);
}

assert.equal(at('label = "π😀"'), "Literal");
assert.equal(at("first = source.value"), "MemberExpression");
assert.equal(at("second = { value: new Example() }"), "object with new");
assert.equal(at("unset"), "VariableDeclarator");
assert.equal(at("observe(first);"), "CallExpression");
assert.equal(at("export { label };"), "ExportNamedDeclaration");
