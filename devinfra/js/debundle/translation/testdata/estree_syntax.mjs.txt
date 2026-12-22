"use strict";
import def, { a as b, "q r" as c } from "./x.mjs";
import * as ns from "./y.mjs" with { type: "json" };
export * from "./z.mjs";
export * as zz from "./z.mjs";
export { b as "str", c };
export default class extends Object {
  static #p = 1;
  #q;
  get g() {
    return this.#q;
  }
  static {
    this.s = 1;
  }
  [b]() {}
  m() {
    return #q in this;
  }
}
export const e1 = 1,
  e2 = 2;
let x = 1,
  y;
var { p, q: [r, , ...s] = [], ...t } = {};
function* gen(a = 1, ...rest) {
  yield* rest;
  yield;
}
async function af() {
  for await (const v of []);
  await 1;
}
label: for (let i = 0; i < 3; i++) {
  if (i) continue label;
  else break;
}
for (x in {});
for (const [k] of []);
while (0) {}
do {} while (0);
try {
  throw new Error("e");
} catch {
} finally {
  debugger;
}
try {
} catch ({ message }) {}
switch (x) {
  case 1:
    x++;
  default:
    --x;
}
const o = {
  a,
  b: 2,
  [x]: 3,
  m() {},
  get z() {
    return 1;
  },
  set z(v) {},
  ...o2,
  __proto__: null,
  1: 1,
  s: 2,
};
const arr = [1, , ...arr2];
x = y ??= x?.y?.[z]?.(1);
const t2 = tag`a${x}b\u{d800}`;
const t3 = `\u{d800}${1}`;
const n = -1n + 1e400 + 0x10 + /re/gi.source.length;
const fe = function named() {
  return new.target;
};
const ar = async (a) => a;
const im = import("./m.mjs", { with: {} }) || import.meta.url;
(1, 2);
((x = typeof void delete o.a), !x, ~x, +x);
x = a ? b : c instanceof d;
const nul = null,
  tru = true,
  s16 = "\ud800";
export * as "quoted name" from "./z.mjs";
export { x as "x name", y as "y name" };
class Base {
  constructor(v) {
    this.v = v;
  }
  static #s() {}
  #m() {
    return Base.#s;
  }
}
class Derived extends Base {
  constructor() {
    super(1);
    super.method?.();
  }
}
const lazy = import("./lazy.mjs");
const raw = String.raw`\unicode`;
for (;;) {
  if (x) break;
}
const arrow = () => {
  return ({ [x]: y = 1 } = {});
};
const { [x]: renamed = 2, "lit key": litValue } = {};
await using resource = null;
{
  using inner = null;
}
switch (x) {
  case 2:
}
x **= 2;
x ||= y;
x >>>= 1;
