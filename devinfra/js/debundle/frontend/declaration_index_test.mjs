import { strict as assert } from "node:assert";
import { declarationIndex } from "./declaration_index.mjs";

const source = `// 🌱
const value = 1;
let total = value;
function update(value) {
  total = value;
  {
    let value = 4;
    total += value;
  }
  return total;
}
export { update as run, value as seed };
`;
const index = declarationIndex(source);
const [outer, initialize, update, exports] = index.rows;
const outerValue = outer.bindings.find((binding) => binding.name === "value").key;
const parameter = update.bindings.find((binding) => binding.name === "value").key;
const shadow = update.bindings.findLast((binding) => binding.name === "value").key;
const total = initialize.bindings.find((binding) => binding.name === "total").key;

assert.notEqual(outerValue, parameter);
assert.notEqual(parameter, shadow);
assert.equal(outer.byteStart, Buffer.byteLength("// 🌱\n", "utf8"));
assert.equal(outer.byteLength, Buffer.byteLength("const value = 1;", "utf8"));
assert.deepEqual(
  initialize.reads.map(({ binding }) => binding),
  [outerValue]
);
assert.deepEqual(
  update.writes.filter(({ binding }) => binding === total).map(({ readsPrevious }) => readsPrevious),
  [false, true]
);
assert.ok(update.reads.some(({ binding }) => binding === parameter));
assert.ok(update.reads.some(({ binding }) => binding === shadow));
assert.deepEqual(outer.users, [{ binding: outerValue, units: [1, 3] }]);
assert.deepEqual(
  exports.map(({ name, exported }) => [name, exported]),
  [
    ["update", "run"],
    ["value", "seed"],
  ]
);
assert.ok(exports.every(({ binding }) => typeof binding === "string"));
assert.equal(JSON.parse(JSON.stringify(index)).bytes, Buffer.byteLength(source, "utf8"));
