import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const buffer = new DataView(new ArrayBuffer(8));
function bits(value) {
  if (Number.isNaN(value)) return "NaN";
  buffer.setFloat64(0, value);
  return buffer.getBigUint64(0).toString();
}
const native = [
  ...[Math.min, Math.max].flatMap((fn) => [fn(), fn(0, -0), fn(-0, 0), fn(12, -3, 7)]),
  Number(),
  Number(null),
  Number(true),
  Number("-0", 4),
  Math.clz32(),
  ...[0, 1, -1, 2147483648, 4294967297, "4", 0.75, NaN].map(Math.clz32),
  ...[Math.abs, Math.floor].flatMap((fn) => [fn(), fn(-0), fn(-1.75), fn("1.75"), fn(Infinity)]),
  parseFloat(),
  ...[
    "3.125.9",
    "\uFEFF+.5e2px",
    "1e+",
    "-0tail",
    "-Infinitytail",
    "x",
    "0x10",
    "4e500",
    "-4e-500",
    12,
    "1\uD8002",
  ].map(parseFloat),
];
const output = execFileSync(process.env.EDITOR_NUMBERS, { encoding: "utf8" });
assert.deepEqual(output.trimEnd().split("\n"), native.map(bits));
