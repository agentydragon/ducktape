import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const array = [10, 20, 30];
delete array[1];
const receiver = {};
const mapped = array.map(function () {
  return this;
}, receiver);
const filtered = array.filter((_, i) => i);
const reduced = array.reduce((acc, item) => acc + item, 2);
const visited = array.forEach((_, i) => i);

const fail = () => {
  throw new Error("unexpected visit");
};
const sparse = [0, 10, 20];
delete sparse[1];
const middle = (item, i) => {
  if (i !== 1) return false;
  assert.equal(item, 10);
  return true;
};
const hole = sparse.some(middle);
Object.setPrototypeOf(sparse, Object.assign(Object.create(Array.prototype), { 1: 10 }));
const inherited = sparse.some(middle);
Object.setPrototypeOf(sparse, Array.prototype);
const found = sparse.some(
  function (item, i, source) {
    assert.equal(this.array, source);
    assert.equal(item, source[i]);
    return item;
  },
  { array: sparse }
);
const early = [{}, 0, 1];
early.constructor = null;
const stopBefore = (limit) => (item, i) => {
  if (i === limit) throw new Error("too far");
  return item;
};
const changed = [1, 0, 0];
const afterMutation = changed.every((item, i, source) => {
  if (i === 0) {
    source[1] = 7;
    delete source[2];
    source[3] = 0;
  }
  source.last = i;
  return item;
});
sparse.some = () => "replaced";
const native = [
  mapped.length === 3,
  !(1 in mapped),
  mapped[2] === receiver,
  filtered.length === 1,
  filtered[0] === 30,
  reduced === 42,
  visited === undefined,
  [].some(fail) === false,
  [].every(fail) === true,
  hole === false,
  inherited === true,
  found === true,
  early.some(stopBefore(1)) === true,
  early.every(stopBefore(2)) === false,
  afterMutation === true,
  changed.last === 1,
  sparse.some(fail) === "replaced",
];
for (const name of ["some", "every"]) {
  assert.throws(
    () =>
      ["sentinel"][name]((item) => {
        throw item;
      }),
    (error) => {
      native.push(error);
      return error === "sentinel";
    }
  );
}
for (const name of ["some", "every", "map", "filter", "forEach", "reduce"]) {
  for (const args of [[], [null], [{}]]) {
    assert.throws(
      () => [][name](...args),
      (error) => {
        native.push(error.name);
        return error instanceof TypeError;
      }
    );
  }
  for (const abrupt of [true, false]) {
    const length = {
      valueOf() {
        this.seen = true;
        if (abrupt) throw this;
        return 4294967296;
      },
    };
    const borrowed = {
      check: [][name],
      length,
      get 0() {
        throw new Error("index");
      },
    };
    assert.throws(
      () => borrowed.check(null),
      (error) => {
        assert.equal(length.seen, true);
        native.push(error === length ? "length" : error.name);
        return abrupt ? error === length : error instanceof TypeError;
      }
    );
  }
}
const model = execFileSync(process.env.ARRAY_CALLBACKS_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model, native.map(String));
