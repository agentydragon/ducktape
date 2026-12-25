import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const values = [
  "",
  "\ufeff \r\t",
  "  -0001\u2028",
  "+",
  "-0",
  "+0017",
  "0b1100",
  "0XfF",
  "0o712",
  "-0xA",
  "+0B1",
  "0xbadg",
  "0o8",
  "0b2",
  "0x",
  "1e3",
  "3.0",
  "1_000",
  "42n",
  "１２",
  "1 2",
  "\u200b7",
  "9007199254740993",
  "-9223372036854775809",
  "0x" + "f".repeat(257),
  "9".repeat(1300),
  0,
  -0,
  -27,
  1.5,
  NaN,
  Infinity,
  -Infinity,
  Number.MIN_VALUE,
  1e23,
  -(2 ** 127),
  Number.MAX_VALUE,
];
const encode = (v) => {
  if (typeof v === "string") return "s" + v;
  const bits = new DataView(new ArrayBuffer(8));
  bits.setFloat64(0, v);
  return "n" + bits.getBigUint64(0);
};
const expected = values.map((value) => {
  try {
    return String(BigInt(value));
  } catch (error) {
    return error.name;
  }
});
const actual = execFileSync(process.env.BIGINT_CONVERSION, values.map(encode), { encoding: "utf8" });
assert.deepEqual(actual.trimEnd().split("\n"), expected);
