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

const declarationExports = declarationIndex(`export const a = 1, b = a;\nexport default a;\nexport { a as alias };`);
assert.deepEqual(
  declarationExports.exports.map(({ name, exported, live }) => [name, exported, live]),
  [
    ["a", "a", true],
    ["b", "b", true],
    ["a", "default", false],
    ["a", "alias", true],
  ]
);

const liveDefaultAlias = declarationIndex("const a = 1;\nexport { a as default };\n");
assert.deepEqual(
  liveDefaultAlias.exports.map(({ live }) => live),
  [true]
);
const nestedDefault = declarationIndex("export default (function inner() {});\n");
assert.deepEqual(nestedDefault.exports, []);
assert.deepEqual(
  declarationExports.rows[0].bindings.map(({ name, start, scope }) => [name, start, scope]),
  [["a", "export const a = 1, b = a;".indexOf("a"), "module"]]
);
assert.deepEqual(
  declarationExports.rows[1].bindings.map(({ name, start, scope }) => [name, start, scope]),
  [["b", "export const a = 1, b = a;".indexOf("b"), "module"]]
);

const duplicateDeclarations = Array.from({ length: 64 }, (_, i) => `var shared = ${i};`);
duplicateDeclarations.push(...Array.from({ length: 64 }, () => "shared++;"));
const repeated = declarationIndex(duplicateDeclarations.join("\n"));
const sharedKey = repeated.rows[0].bindings[0].key;
const sharedUsers = repeated.rows.flatMap((row) => row.users.filter(({ binding }) => binding === sharedKey));
assert.equal(sharedUsers.length, 1);
assert.equal(sharedUsers[0].units.length, 64);

const destructured = declarationIndex("const { first = 1, second: renamed = 2 } = {};\n");
const writes = destructured.rows.flatMap((row) => row.writes);
assert.equal(writes.length, 2);
assert.equal(
  new Set(writes.map(({ binding, start, readsPrevious }) => `${binding}:${start}:${readsPrevious}`)).size,
  writes.length
);

const manyUnits = Array.from({ length: 5000 }, (_, i) => `const binding${i} = ${i};`).join("\n");
const large = declarationIndex(manyUnits);
assert.equal(large.rows.length, 5000);
assert.equal(large.rows.at(-1).bindings[0].name, "binding4999");
assert.equal(large.bytes, Buffer.byteLength(manyUnits, "utf8"));
