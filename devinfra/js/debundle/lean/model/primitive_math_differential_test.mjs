import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";

const buffer = new DataView(new ArrayBuffer(8));
function bits(value) {
  if (Number.isNaN(value)) return "NaN";
  buffer.setFloat64(0, value);
  return buffer.getBigUint64(0).toString();
}
const coordinates = [-Infinity, -1, -0, 0, 1, Infinity, NaN];
const native = [
  ...[Math.min, Math.max].flatMap((fn) => [
    fn(),
    fn(0, -0),
    fn(-0, 0),
    fn(12, -3, 7),
    fn(NaN),
    fn("1"),
    fn(NaN, 1),
    fn(1, undefined),
    fn("bad", 0),
    fn("-0", null),
    fn(true, "2.5", false),
  ]),
  Math.imul(),
  Math.imul(3),
  Math.imul(4294967295, 4294967295),
  Math.imul(2147483648, 3),
  Math.imul(4294967297, -3),
  Math.imul(-2.9, "3.8"),
  Math.imul(Infinity, 9),
  Math.imul(NaN, true),
  Math.imul(null, 4),
  Math.imul("0xff", true, 99),
  Math.trunc(),
  Math.trunc(-0),
  Math.trunc(-0.75),
  Math.trunc(-1.75),
  Math.trunc("1.75", 3),
  Math.trunc(Infinity),
  Math.trunc(-Infinity),
  Math.trunc(NaN),
  Math.trunc("bad"),
  Math.trunc(null),
  Math.trunc(true),
  Math.trunc(-Number.MIN_VALUE),
  Math.trunc(Number.MAX_VALUE),
  ...[Math.sign].flatMap((fn) => [
    fn(),
    fn(0),
    fn(-0),
    fn(-2.5),
    fn(3.5),
    fn(NaN),
    fn(Infinity),
    fn(-Infinity),
    fn("-0"),
    fn("bad"),
    fn(null),
    fn(true),
    fn(undefined),
  ]),
  ...coordinates.flatMap((y) => coordinates.map((x) => Math.atan2(y, x))),
  Math.atan2(),
  Math.atan2(1),
  Math.atan2("-0", "-1"),
  Math.atan2(true, null),
  Math.atan2("1", 2, "ignored"),
  Math.atan2("bad", 1),
  ...[Math.cos, Math.sin, Math.sqrt].flatMap((fn) => [
    fn(),
    fn(0),
    fn(-0),
    fn(-1),
    fn(1),
    fn(2),
    fn(NaN),
    fn(Infinity),
    fn(-Infinity),
    fn("-0"),
    fn("4", 7),
    fn("bad"),
    fn(null),
    fn(true),
  ]),
];
const output = execFileSync(process.env.PRIMITIVE_MATH, { encoding: "utf8" });
assert.deepEqual(output.trimEnd().split("\n"), native.map(bits));
