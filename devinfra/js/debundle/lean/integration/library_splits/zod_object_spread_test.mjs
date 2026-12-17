import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import path from "node:path";

const input = path.join(import.meta.dirname, "object_spread.mjs");
const spec = path.join(process.env.TEST_TMPDIR, "split.json");
const out = path.join(process.env.TEST_TMPDIR, "out");
writeFileSync(spec, JSON.stringify([{ source: "object_spread.mjs", target: "copy.mjs", units: [0, 1] }]));
execFileSync(process.env.OPERATIONS, [input, spec, out], { encoding: "utf8" });

const { api: emitted } = await import(path.join(out, "object_spread.mjs"));
const moved = await import(path.join(out, "copy.mjs"));
assert.equal(emitted.copyThenOverride, moved.copyThenOverride);
assert.equal(emitted.overrideThenCopy, moved.overrideThenCopy);

for (const { copyThenOverride, overrideThenCopy } of [(await import(input)).api, emitted]) {
  const order = [];
  const hidden = Symbol("hidden");
  const symbol = Symbol("copied");
  const prototype = {
    set __proto__(_) {
      assert.fail("used the inherited setter");
    },
    inherited: true,
  };
  const value = {
    __proto__: prototype,
    get later() {
      order.push("later");
      return "later";
    },
    get 3() {
      order.push("index");
      delete this.later;
      this.newKey = true;
      return this.marker;
    },
    marker: "receiver",
    error: "original",
    get [symbol]() {
      order.push("symbol");
      return this.marker;
    },
  };
  Object.defineProperty(value, hidden, { enumerable: false, value: "hidden" });
  Object.defineProperty(value, "__proto__", { enumerable: true, value: "own", configurable: true });
  const copy = copyThenOverride(value);
  assert.deepEqual(order, ["index", "symbol"]);
  assert.deepEqual(Reflect.ownKeys(copy), ["3", "marker", "error", "__proto__", symbol]);
  assert.equal(Object.getPrototypeOf(copy), Object.prototype);
  for (const key of ["3", "marker", "__proto__", symbol]) {
    assert.deepEqual(Object.getOwnPropertyDescriptor(copy, key), {
      value: key === "__proto__" ? "own" : "receiver",
      writable: true,
      enumerable: true,
      configurable: true,
    });
  }
  assert.equal(copy.error(), "original");
  value.error = "changed";
  assert.equal(copy.error(), "changed");

  const thrown = {};
  const abrupt = {
    get before() {
      order.push("before");
      return 1;
    },
    get stop() {
      order.push("stop");
      throw thrown;
    },
    get after() {
      order.push("after");
      return 3;
    },
  };
  assert.throws(
    () => copyThenOverride(abrupt),
    (error) => error === thrown
  );
  assert.deepEqual(order, ["index", "symbol", "before", "stop"]);
  assert.equal(overrideThenCopy({ error: "original" }).error, "original");
}
