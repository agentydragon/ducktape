import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

function capture(fail) {
  try {
    fail();
  } catch (error) {
    return error;
  }
  assert.fail("BigInt zero-divisor operation returned");
}

const operations = [
  ["division", () => 42n / 0n, "RangeError", "Division by zero"],
  ["remainder", () => 42n % 0n, "RangeError", "Division by zero"],
  ["negative exponent", () => 2n ** -1n, "RangeError", "undefined must be positive"],
  ["unsigned right shift", () => 42n >>> 0n, "TypeError", "BigInts have no unsigned right shift, use >> instead"],
  ["BigInt plus Number", () => 42n + 1, "TypeError", "Cannot mix BigInt and other types, use explicit conversions"],
  ["Number minus BigInt", () => 1 - 42n, "TypeError", "Cannot mix BigInt and other types, use explicit conversions"],
];
const native = operations.map(([name, fail, errorName, message]) => {
  const first = capture(fail);
  const second = capture(fail);
  assert.notEqual(first, second, `${name} should allocate a fresh error per failure`);
  assert.equal(Object.getPrototypeOf(first), globalThis[errorName].prototype);
  assert.equal(first instanceof globalThis[errorName], true);
  assert.equal(first.name, errorName, name);
  assert.equal(first.message, message, name);
  const descriptor = Object.getOwnPropertyDescriptor(first, "message");
  assert.deepEqual(
    [descriptor.value, descriptor.writable, descriptor.enumerable, descriptor.configurable],
    [message, true, false, true]
  );
  let escaped;
  first.marker = "changed";
  try {
    throw first;
  } catch (caught) {
    escaped = caught;
  }
  assert.equal(escaped, first);
  assert.equal(escaped.marker, "changed");
  return [errorName, first.message, true, true, true].join("\t");
});

const model = execFileSync(process.env.BIGINT_ERROR_TEST, { encoding: "utf8" }).trimEnd().split("\n");
assert.deepEqual(model, native);
