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
export function exposed() {
  const nested = 1;
  return nested;
}
export default update;
`;
const index = declarationIndex(source);
const { rows, exports } = index;
const [outer, initialize, update, , exposed, defaultExport] = rows;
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
    ["exposed", "exposed"],
    ["update", "default"],
  ]
);
assert.equal(exports.find(({ exported }) => exported === "run").binding, update.bindings[0].key);
assert.equal(exports.find(({ exported }) => exported === "seed").binding, outerValue);
assert.equal(exports.find(({ exported }) => exported === "default").binding, update.bindings[0].key);
assert.deepEqual(
  exposed.exports.map(({ name, exported }) => [name, exported]),
  [["exposed", "exposed"]]
);
assert.deepEqual(
  defaultExport.exports.map(({ name, exported }) => [name, exported]),
  [["update", "default"]]
);
assert.ok(exports.every(({ binding }) => typeof binding === "string"));
assert.equal(JSON.parse(JSON.stringify(index)).bytes, Buffer.byteLength(source, "utf8"));

const manyUnits = Array.from({ length: 5000 }, (_, i) => `const binding${i} = ${i};`).join("\n");
const large = declarationIndex(manyUnits);
assert.equal(large.rows.length, 5000);
assert.equal(large.rows.at(-1).bindings[0].name, "binding4999");
assert.equal(large.bytes, Buffer.byteLength(manyUnits, "utf8"));
