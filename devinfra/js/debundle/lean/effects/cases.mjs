// Cases for the effect analysis: a small bundle, and for every top-level unit what the analysis must say.
//
//   `world`          the unit touches the environment or runs code the analysis cannot see
//   `pure`           it changes nothing but what it declares
//   `writes a b`     it may change the objects behind these other names, and nothing else
//
// Every expectation here was checked against what JavaScript does. A case whose expectation is `world` where the code
// is in fact harmless is a loss of precision, listed as such; one that says `pure` where the code writes something is a
// bug, and the fuzzer (`../translation/fuzz.mjs`) looks for those.
export const premises = {
  vendor: { "./v.js#make": "kit", "./v.js#kit": "kit" },
  members: { kit: ["extend", "optional"] },
  noWorldHooks: true,
};

export const cases = [
  {
    name: "values and aliases",
    source: `
const a = { n: 0 };
const b = a;
const c = [a, b];
function f() { return 1; }
const d = () => a;
class K { m() { return this; } }
const s = Symbol("s");
const m = new Map();
const re = /x/;
`,
    expect: ["pure", "pure", "pure", "pure", "pure", "pure", "pure", "pure", "pure"],
  },
  {
    name: "writes through aliases reach every name of the object",
    source: `
const a = { n: 0 };
const b = a;
const holder = { k: a };
b.n = 1;
holder.k.n = 2;
`,
    expect: ["pure", "pure", "pure", "writes a b holder", "writes a b holder"],
  },
  {
    name: "a helper writes its argument: each call writes only its own",
    source: `
const p = {};
const q = {};
function set(t, v) { t.v = v; }
set(p, 1);
set(q, 2);
`,
    expect: ["pure", "pure", "pure", "writes p", "writes q"],
  },
  {
    name: "a closure keeps state that its callers change",
    source: `
const next = (() => { let n = 0; return () => ++n; })();
const x = next();
const y = next();
`,
    expect: ["pure", "writes next", "writes next"],
  },
  {
    name: "a closure another unit stored reads a variable the calling unit never mentions",
    source: `
let x = 0;
const registry = {};
registry.read = () => x;
x = 1;
const seen = registry.read();
console.log(seen);
`,
    expect: ["pure", "pure", "writes registry", "writes x", "pure", "world"],
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs" }],
  },
  {
    name: "a function stored in an object and handed to the world: the dispatching unit and a read of its variable keep their order",
    source: `
let x = 0;
const handlers = { set: () => { x = 1; } };
const target = new EventTarget();
target.addEventListener("go", handlers.set);
target.dispatchEvent(new Event("go"));
const seen = x;
console.log(seen);
`,
    reorders: [{ order: [0, 1, 2, 3, 5, 4, 6], behavior: "differs" }],
  },
  {
    name: "a write in a catch block",
    source: `
const o = { n: 0 };
try { throw new Error("x"); } catch (e) { o.n = 1; }
const seen = o.n;
console.log(seen);
`,
    expect: ["pure", "writes o", "pure", "world"],
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a write in a finally block",
    source: `
const o = { n: 0 };
try { o.n = 1; } finally { o.n = 2; }
const seen = o.n;
console.log(seen);
`,
    expect: ["pure", "writes o", "pure", "world"],
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a class: the constructor and a method write `this`",
    source: `
class Box { n = 0; inc() { this.n++; return this.n; } }
const box = new Box();
const other = new Box();
box.inc();
`,
    expect: ["pure", "pure", "pure", "writes box"],
  },
  {
    name: "the world: the console, a global, a call of something unknown",
    throwsInNode: true,
    source: `
console.log("x");
window.title = "t";
unknownGlobal();
`,
    expect: ["world", "world", "world"],
  },
  {
    name: "the standard library: mutators write their object, the rest allocate",
    source: `
const o = { n: 0 };
const list = [];
const m = new Map();
Object.assign(o, { n: 1 });
Object.defineProperty(o, "k", { value: 1, writable: true, configurable: true });
list.push(o);
m.set("k", o);
const keys = Object.keys(o);
const copy = { ...o };
const str = JSON.stringify(o);
`,
    // `list` and `m` hold `o` by the end of the program, so a change of `o` is a change of what they hold
    expect: [
      "pure",
      "pure",
      "pure",
      "writes list m o",
      "writes list m o",
      "writes list",
      "writes m",
      "pure",
      "pure",
      "world",
    ],
  },
  {
    name: "callbacks, call, apply and bind run the function",
    source: `
const t = { n: 0 };
const u = { n: 0 };
function bump(x) { x.n++; }
[1].forEach(() => { t.n++; });
bump.call(null, u);
bump.apply(null, [t]);
const bound = bump.bind(null, u);
bound();
`,
    // `bound` holds `u` as an argument, so a change of `u` is a change of what `bound` holds
    expect: ["pure", "pure", "pure", "writes t", "writes bound u", "writes t", "pure", "writes bound u"],
  },
  {
    name: "accessors and conversion hooks run code",
    throwsInNode: true,
    source: `
const g = { get v() { console.log("g"); return 1; } };
const r = g.v;
const h = { valueOf() { return 1; } };
const s = h + 1;
const w = { valueOf() { window.x = 1; return 1; } };
const z = w + 1;
`,
    expect: ["pure", "world", "pure", "pure", "pure", "world"],
  },
  {
    name: "a handler the world calls may assign a variable",
    throwsInNode: true,
    source: `
let ready = false;
window.addEventListener("load", () => { ready = true; });
const r = ready;
`,
    expect: ["pure", "world", "pure"],
  },
  {
    name: "a conditional alias, a loop and a pattern write what they may reach",
    source: `
const a = { n: 0 };
const b = { n: 0 };
const p = Math.max(1, 2) > 1 ? a : b;
p.n = 1;
for (const x of [a, b]) x.n++;
const { n } = a;
`,
    expect: ["pure", "pure", "pure", "writes a b p", "writes a b p", "pure"],
  },
  {
    name: "a generator's body runs when the iterator is advanced, not when it is created",
    source: `
const o = { n: 0 };
const gen = (function* () { o.n = 5; yield 1; })();
gen.next();
const v = o.n === 5 ? "five" : "zero";
console.log(v);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "an async function resumes after the program: two calls keep the order of their continuations",
    source: `
const box = {};
const log = [];
async function a() { await null; box.v.push("a"); }
async function b() { await null; box.v.push("b"); }
a();
b();
box.v = log;
Promise.resolve().then(() => console.log(log.join()));
`,
    reorders: [{ order: [0, 1, 2, 3, 5, 4, 6, 7], behavior: "differs" }],
  },
  {
    name: "a call deeper than the analysis follows still runs the callee",
    source: `
const o = { n: 0 };
const f9 = () => { o.n = 1; };
const f8 = () => { f9(); };
const f7 = () => { f8(); };
const f6 = () => { f7(); };
const f5 = () => { f6(); };
const f4 = () => { f5(); };
const f3 = () => { f4(); };
const f2 = () => { f3(); };
const f1 = () => { f2(); };
f1();
const v = o.n === 1 ? "one" : "zero";
console.log(v);
`,
    reorders: [{ order: [0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 11, 10, 12], behavior: "differs" }],
  },
  {
    name: "a call through more functions than the analysis follows still runs one of them",
    source: `
const o = { n: 0 };
const fs = [() => 0, () => 1, () => 2, () => 3, () => 4, () => 5, () => 6, () => 7, () => 8, () => 9, () => 10, () => 11, () => 12, () => 13, () => 14, () => 15, () => 16, () => 17, () => 18, () => 19, () => 20, () => { o.n = 1; }];
const pick = fs[Date.now() > 0 ? 21 : 0];
pick();
const v = o.n === 1 ? "one" : "zero";
console.log(v);
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs" }],
  },
  {
    name: "constructors nested deeper than the analysis follows still run",
    source: `
const o = { n: 0 };
class C9 { constructor() { o.n = 1; } }
class C8 { constructor() { new C9(); } }
class C7 { constructor() { new C8(); } }
class C6 { constructor() { new C7(); } }
class C5 { constructor() { new C6(); } }
class C4 { constructor() { new C5(); } }
class C3 { constructor() { new C4(); } }
class C2 { constructor() { new C3(); } }
class C1 { constructor() { new C2(); } }
new C1();
const v = o.n === 1 ? "one" : "zero";
console.log(v);
`,
    reorders: [{ order: [0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 11, 10, 12], behavior: "differs" }],
  },
  {
    name: "instanceof runs the right operand's Symbol.hasInstance",
    source: `
const o = { n: 0 };
class Odd { static [Symbol.hasInstance](x) { o.n = 1; return true; } }
const t = 1 instanceof Odd;
const v = o.n === 1 ? "one" : "zero";
console.log(v);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "state of a module outside the tree: a write and a read keep their order",
    source: `
import { lib } from "%VENDOR%";
lib.settings.debug = true;
const d = lib.settings.debug ? "on" : "off";
console.log(d);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a handler assigns a variable: the unit that dispatches the event and a branch on the variable keep their order",
    source: `
let ready = false;
const cfg = { mode: "a" };
const et = new EventTarget();
et.addEventListener("go", () => { ready = true; });
if (ready) { cfg.mode = "b"; }
et.dispatchEvent(new Event("go"));
console.log(cfg.mode);
`,
    reorders: [{ order: [0, 1, 2, 3, 5, 4, 6], behavior: "differs" }],
  },
  {
    name: "a getter runs when the property is read",
    source: `
const o = { n: 0 };
const g = { get v() { o.n = 1; return 1; } };
const r = g.v;
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "a setter runs when the property is assigned",
    source: `
const o = { n: 0 };
const g = { set v(x) { o.n = x; } };
g.v = 1;
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "a class accessor, on the prototype and static, runs when read",
    source: `
const o = { n: 0 };
class K { get v() { o.n = 1; return 1; } static get s() { o.m = 2; return 2; } }
const k = new K();
const r = k.v;
const t = K.s;
const w = (o.n === 1 ? "one" : "zero") + (o.m === 2 ? "two" : "none");
console.log(w);
`,
    reorders: [
      { order: [0, 1, 2, 3, 5, 4, 6], behavior: "differs" },
      { order: [0, 1, 2, 5, 3, 4, 6], behavior: "differs" },
    ],
  },
  {
    name: "an accessor defined with defineProperty runs when read",
    source: `
const o = { n: 0 };
const g = {};
Object.defineProperty(g, "v", { get() { o.n = 1; return 1; } });
const r = g.v;
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs" }],
  },
  {
    name: "a method found on a prototype set with __proto__ in a literal runs",
    source: `
const o = { n: 0 };
const base = { m() { o.n = 1; } };
const d = { __proto__: base };
d.m();
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs" }],
  },
  {
    name: "a method found on a prototype set with Object.setPrototypeOf runs",
    source: `
const o = { n: 0 };
const base = { m() { o.n = 1; } };
const d = {};
Object.setPrototypeOf(d, base);
d.m();
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 3, 5, 4, 6], behavior: "differs" }],
  },
  {
    name: "a method found on a prototype set by assigning __proto__ runs",
    source: `
const o = { n: 0 };
const base = { m() { o.n = 1; } };
const d = {};
d.__proto__ = base;
d.m();
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 3, 5, 4, 6], behavior: "differs" }],
  },
  {
    name: "the prototype of an instance is the class's: a patch reaches every instance",
    source: `
const o = { n: 0 };
class K { m() { return 1; } }
const k = new K();
Object.getPrototypeOf(k).m = () => { o.n = 1; return 2; };
const r = k.m();
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5, 6], behavior: "differs" }],
  },
  {
    name: "Object.fromEntries holds the values of its entries",
    source: `
const objA = { n: 0 };
const r = Object.fromEntries([["a", objA]]);
r.a.n = 1;
const w = objA.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "new Set iterates an iterable the program defined",
    source: `
const o = { n: 0 };
class It { [Symbol.iterator]() { o.n = 1; return [1][Symbol.iterator](); } }
const it = new It();
const s = new Set(it);
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs" }],
  },
  {
    name: "Array.from iterates an iterable the program defined",
    source: `
const o = { n: 0 };
class It { [Symbol.iterator]() { o.n = 1; return [1][Symbol.iterator](); } }
const it = new It();
const s = Array.from(it);
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs" }],
  },
  {
    name: "++ converts its operand: valueOf runs",
    source: `
const o = { n: 0 };
let x = { valueOf() { o.n = 1; return 1; } };
x++;
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "a standard function converts its arguments: valueOf runs",
    source: `
const o = { n: 0 };
const x = { valueOf() { o.n = 1; return 1.5; } };
const m = Math.floor(x);
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "String(x) and join convert: toString runs",
    source: `
const o = { n: 0 };
const x = { toString() { o.n = 1; return "x"; } };
const m = [x].join();
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "a JSON.parse reviver runs",
    source: `
const o = { n: 0 };
const p = JSON.parse("[1]", (k, v) => { o.n = 1; return v; });
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "converting an array of callbacks calls none of them",
    source: `
const o = { n: 0 };
const hs = [];
hs.push(() => { o.n = 1; });
hs.push(() => { o.n = 2; });
const w = o.n === 0 ? "zero" : "other";
console.log(w);
`,
    reorders: [{ order: [0, 1, 4, 2, 3, 5], behavior: "same", accepted: true }],
  },
  {
    name: "a variable the world's handler reads: what is assigned to it afterwards is the world's too",
    source: `
let x = { n: 0 };
const target = { n: 0 };
const et = new EventTarget();
et.addEventListener("go", () => { x.n = 1; });
x = target;
const before = target.n;
et.dispatchEvent(new Event("go"));
console.log(before, target.n);
`,
    reorders: [{ order: [0, 1, 2, 3, 4, 6, 5, 7], behavior: "differs" }],
  },
  {
    name: "resolving a thenable runs its then after the program, in the order they were resolved",
    source: `
const log = [];
const t1 = { then(r) { log.push("t1"); r(1); } };
const t2 = { then(r) { log.push("t2"); r(2); } };
Promise.resolve(t1);
Promise.resolve(t2);
Promise.resolve().then(() => console.log(log.join()));
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs" }],
  },
  {
    name: "a promise executor that resolves a thenable keeps the order",
    source: `
const log = [];
const t1 = { then(r) { log.push("t1"); r(1); } };
const t2 = { then(r) { log.push("t2"); r(2); } };
new Promise((res) => res(t1));
new Promise((res) => res(t2));
Promise.resolve().then(() => console.log(log.join()));
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs" }],
  },
  {
    name: "Symbol.toPrimitive runs when an operator converts",
    source: `
const o = { n: 0 };
const x = { [Symbol.toPrimitive]() { o.n = 1; return 1; } };
const y = x + 1;
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "spreading an iterable the program defined runs its iterator",
    source: `
const o = { n: 0 };
const it = { [Symbol.iterator]() { o.n = 1; return [1][Symbol.iterator](); } };
const arr = [...it];
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "JSON.stringify runs toJSON",
    source: `
const o = { n: 0 };
const x = { toJSON() { o.n = 1; return 1; } };
const s = JSON.stringify(x);
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "accessors the program defined are run, not given up on",
    source: `
const o = { n: 0 };
const g = { get v() { o.n = 1; return 2; }, set w(x) { o.m = x; } };
const r = g.v;
g.w = 3;
class K { get z() { return o.n; } }
const k = new K();
const z = k.z;
`,
    expect: ["pure", "pure", "writes o", "writes g o", "pure", "pure", "pure"],
  },
  {
    name: "a property of an object the world holds is read like any other (premise P3)",
    throwsInNode: true,
    source: `
const cfg = { mode: "a" };
window.addEventListener("x", () => cfg.mode);
const m = cfg.mode;
cfg.mode = "b";
`,
    expect: ["pure", "world", "pure", "writes cfg"],
  },
  {
    name: "without premise P3 a property of an object the world holds may run a getter the world added",
    throwsInNode: true,
    premises: {},
    source: `
const cfg = { mode: "a" };
window.addEventListener("x", () => cfg.mode);
const m = cfg.mode;
cfg.mode = "b";
`,
    expect: ["pure", "world", "world", "world writes cfg m"],
  },
  {
    name: "a getter the world made runs code the analysis cannot see",
    source: `
import { mk } from "%VENDOR%";
const o = { n: 0 };
globalThis.__cb = () => { o.n = 1; return 1; };
const g = {};
Object.defineProperty(g, "v", mk());
const r = g.v;
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 3, 4, 6, 5, 7], behavior: "differs" }],
  },
  {
    name: "a handler the world calls reads a variable that a later unit initializes",
    source: `
const et = new EventTarget();
et.addEventListener("go", () => { console.log(typeof late); });
const late = 5;
et.dispatchEvent(new Event("go"));
`,
    reorders: [{ order: [0, 1, 3, 2], behavior: "differs" }],
  },
  {
    name: "an object a handler assigns to a variable: writing it through another name is unknown code",
    source: `
let h = null;
const et = new EventTarget();
et.addEventListener("go", () => { h = { n: 0 }; });
et.dispatchEvent(new Event("go"));
const t = h;
t.n = 1;
const w = h.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 3, 4, 6, 5, 7], behavior: "differs" }],
  },
  {
    name: "a method called through a Map value",
    source: `
const o = { n: 0 };
const m = new Map([["k", () => { o.n = 1; }]]);
m.get("k")();
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "a callback stored in an array and called by forEach",
    source: `
const o = { n: 0 };
const hs = [() => { o.n = 1; }];
hs.forEach((h) => h());
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "a static method called through this in a static block",
    source: `
const o = { n: 0 };
class K { static m() { o.n = 1; } static { K.m(); } }
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a class field initializer with an effect",
    source: `
const o = { n: 0 };
class K { f = (o.n = 1); }
const k = new K();
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "a default parameter with an effect",
    source: `
const o = { n: 0 };
function f(x = (o.n = 1)) { return x; }
f();
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "a computed key with an effect",
    source: `
const o = { n: 0 };
const t = { [(o.n = 1, "k")]: 1 };
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "an optional call",
    source: `
const o = { n: 0 };
const f = () => { o.n = 1; };
f?.();
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "a tagged template",
    source: `
const o = { n: 0 };
const tag = (s) => { o.n = 1; return s; };
const t = tag\`x\`;
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "a bound function called later",
    source: `
const o = { n: 0 };
const f = function () { o.n = this.k; };
const b = f.bind({ k: 1 });
b();
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs" }],
  },
  ...[false, true].map((noWorldHooks) => ({
    name: `Reflect.apply of Object.defineProperty installs an observable getter (P3 ${noWorldHooks})`,
    premises: { noWorldHooks },
    source: `
const o = { n: 0 };
const obj = {};
Reflect.apply(Object.defineProperty, null, [obj, "g", { get() { o.n++; return 1; } }]);
obj.g;
const seen = o.n;
console.log(seen);
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs", stdoutDiffers: true }],
  })),
  {
    name: "an aliased Reflect.apply forwards an aliased intrinsic setter",
    premises: {},
    source: `
function install() { const apply = Reflect.apply, set = Reflect.set; apply(set, null, [Array, "isArray", () => false]); }
install();
const result = Array.isArray([]);
console.log(result);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs", stdoutDiffers: true }],
  },
  {
    name: "Reflect.apply reads inherited indices on the list and calls with the explicit receiver",
    premises: {},
    source: `
const receiver = {};
const proto = { get 0() { return this.argument; } };
const list = { __proto__: proto, argument: 9, length: 1 };
function assign(value) { this.n = value; }
Reflect.apply(assign, receiver, list);
const result = receiver.n;
console.log(result);
`,
    reorders: [
      { order: [1, 0, 2, 3, 4, 5, 6], behavior: "same", accepted: true },
      { order: [0, 1, 2, 3, 5, 4, 6], behavior: "differs", stdoutDiffers: true },
    ],
  },
  {
    name: "apply converts length and reads inherited indices even when the target ignores arguments",
    premises: {},
    source: `
const meter = { length: 0, index: 0 };
const proto = { get 0() { this.meter.index++; return 1; } };
const list = { __proto__: proto, meter, length: { valueOf() { meter.length++; return 1; } } };
function noop() {}
Reflect.apply(noop, null, list);
const indexed = meter.index;
noop.apply(null, list);
const converted = meter.length;
console.log(indexed, converted);
`,
    reorders: [
      { order: [0, 1, 2, 3, 5, 4, 6, 7, 8], behavior: "differs", stdoutDiffers: true },
      { order: [0, 1, 2, 3, 4, 5, 7, 6, 8], behavior: "differs", stdoutDiffers: true },
    ],
  },
  {
    name: "Reflect.apply",
    source: `
const o = { n: 0 };
const f = () => { o.n = 1; };
Reflect.apply(f, null, []);
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "a function made by new Function",
    source: `
const o = { n: 0 };
globalThis.__o = o;
const f = new Function("__o.n = 1");
f();
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 3, 5, 4, 6], behavior: "differs" }],
  },
  {
    name: "sort comparator",
    source: `
const o = { n: 0 };
const a = [2, 1];
a.sort((x, y) => { o.n = 1; return x - y; });
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "replace callback",
    source: `
const o = { n: 0 };
const s = "abc".replace("b", () => { o.n = 1; return "x"; });
const w = o.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "Object.freeze changes what Object.isFrozen reads",
    source: `
const o = { n: 0 };
Object.freeze(o);
const f = Object.isFrozen(o) ? "frozen" : "open";
console.log(f);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "reverse and pop change the array a later read sees",
    source: `
const a = [1, 2, 3];
a.reverse();
a.pop();
const f = a.join();
console.log(f);
`,
    reorders: [{ order: [0, 3, 1, 2, 4], behavior: "differs" }],
  },
  {
    name: "shift and splice change the array a later read sees",
    source: `
const a = [1, 2, 3];
a.shift();
a.splice(0, 1);
const f = a.length === 1 ? "one" : "other";
console.log(f);
`,
    reorders: [{ order: [0, 3, 1, 2, 4], behavior: "differs" }],
  },
  {
    name: "Set delete and Map clear change what a later read sees",
    source: `
const s = new Set([1, 2]);
s.delete(1);
const f = s.has(1) ? "has" : "not";
console.log(f);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "an object copied by spread holds the same inner object",
    source: `
const a = { n: 0 };
const holder = { k: a };
const copy = { ...holder };
copy.k.n = 1;
const w = a.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs" }],
  },
  {
    name: "an object a handler stores into an object the world holds: reading and writing it keep their order",
    source: `
const box = {};
const et = new EventTarget();
et.addEventListener("go", () => { box.v = { n: 0 }; });
et.dispatchEvent(new Event("go"));
const t = box.v;
t.n = 1;
const w = box.v.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 3, 4, 6, 5, 7], behavior: "differs" }],
  },
  {
    name: "a computed key reads every property",
    source: `
const a = { n: 0 };
const o = { x: a };
const k = ["x", "y"][0];
const t = o[k];
t.n = 1;
const w = a.n === 1 ? "one" : "zero";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 3, 5, 4, 6], behavior: "differs" }],
  },
  {
    name: "the same call made by two units writes in both",
    source: `
const o = { n: 0 };
const bump = () => { o.n++; };
const twice = () => { bump(); };
twice();
twice();
const w = o.n === 2 ? "two" : "other";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 3, 5, 4, 6], behavior: "differs" }],
  },
  {
    name: "a loop stores through a variable it assigns later in its body",
    source: `
const a = { n: 0 };
const b = { n: 0 };
let p = a;
for (const i of [1, 2]) { p.n = i; p = b; }
const w = b.n === 2 ? "two" : "other";
console.log(w);
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs" }],
  },
  {
    name: "vendor premise: listed functions and their members allocate, others are the world",
    throwsInNode: true,
    source: `
import { make, kit, other } from "./v.js";
const s = make("x");
const t = s.extend({ y: 1 }).optional();
const k = kit();
other();
const u = s.parse(1);
`,
    expect: ["pure", "pure", "pure", "world", "world"],
    imports: [
      { from: "./v.js", local: "make", imported: "make" },
      { from: "./v.js", local: "kit", imported: "kit" },
      { from: "./v.js", local: "other", imported: "other" },
    ],
  },
  {
    // A module that imports this one back (a cycle) can have given `globalThis.notify` a closure over `observe`.
    name: "an exported function can be called by the world, and so can what it reads",
    throwsInNode: true,
    source: `
let state = 0;
export function observe() { return state; }
state = 1;
globalThis.notify();
`,
    expect: ["pure", "pure", "writes state", "world writes observe state"],
  },
  {
    name: "reading an intrinsic prototype and calling its methods changes nothing",
    source: `
const o = { x: 1 };
const has = Object.prototype.hasOwnProperty.call(o, "x");
const same = Object.getPrototypeOf(o) === Object.prototype;
const doubled = [1, 2].map((v) => v * 2);
const ctor = o.constructor === Object;
`,
    expect: ["pure", "pure", "pure", "pure", "pure"],
  },
  {
    name: "the legacy static state of RegExp that exec writes",
    source: `
/(a)(b)/.exec("ab");
const first = RegExp.$1;
console.log(first);
`,
    premises: {},
    reorders: [{ order: [1, 0, 2], behavior: "differs" }],
  },
  {
    name: "a match in a helper changes an earlier read of the last capture",
    source: `
function search() { "abc".search(/(b)/); }
const prior = RegExp.lastParen;
search();
console.log(prior);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "an aliased computed RegExp read observes replaceAll",
    source: `
const R = RegExp;
const key = "$2";
"xy".replaceAll(/(x)(y)/g, "");
const seen = R[key];
console.log(seen);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "no legacy observer: matching need not precede unrelated output",
    source: `
const found = /(a)/.test("a");
console.log("independent");
console.log(found);
`,
    reorders: [{ order: [1, 0, 2], behavior: "same", accepted: true }],
  },
  {
    name: "a literal computed global definer in a skipped generator",
    source: `
function* install() { Object["defineProperty"](globalThis, "Array", { value: { isArray() { return false; } }, configurable: true }); yield 1; }
install().next();
const seen = Array.isArray([]);
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a standard function called through a computed name",
    source: `
const k = "defineProperty";
Object[k](Object.prototype, "tag", { value: "patched", configurable: true });
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a standard function forwarded through a spread wrapper",
    source: `
const apply = (f, ...a) => f(...a);
apply(Object.defineProperty, Object.prototype, "tag", { value: "patched", configurable: true });
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "same-spelled local copies can patch different statics in a skipped generator",
    source: `
function* install() { { const C = Array; C.tag = 1; } { const C = Object; C.tag = 2; } yield 1; }
install().next();
const seen = Object.tag;
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a direct prototype copy keeps the patch while private literal constants commute",
    source: `
const a = 3;
const b = 5;
function* install() { const proto = Object.prototype; proto.tag = 9; yield 1; }
install().next();
const seen = ({}).tag;
console.log(a + b, seen);
`,
    reorders: [
      { order: [1, 0, 2, 3, 4, 5], behavior: "same", accepted: true },
      { order: [0, 1, 2, 4, 3, 5], behavior: "differs" },
    ],
  },
  {
    name: "a patch through an alias in code the analysis does not run",
    source: `
function* g() { const O = Object; O.prototype.tag = "patched"; yield 1; }
g().next();
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a global defined with defineProperty on the global object",
    source: `
Object.defineProperty(globalThis, "Array", { value: class { static isArray() { return "patched"; } }, configurable: true, writable: true });
const r = Array.isArray([]);
console.log(r);
`,
    reorders: [{ order: [1, 0, 2], behavior: "differs" }],
  },
  {
    name: "a copied computed Reflect member keeps its target through a spread",
    source: `
const method = "defineProperty";
const define = Reflect[method];
define(...[Object.prototype, "tag", { value: "patched" }]);
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "a copied global definer leaves an unrelated intrinsic read independent",
    source: `
const define = Object.defineProperty;
define(globalThis, "Array", { value: { isArray() { return false; } }, configurable: true });
const count = Math.max(1, 2);
const seen = Array.isArray([]);
console.log(count, seen);
`,
    reorders: [
      { order: [0, 2, 1, 3, 4], behavior: "same", accepted: true },
      { order: [0, 3, 1, 2, 4], behavior: "differs" },
    ],
  },
  {
    // P1 does not hold when the bundle itself changes an intrinsic: even the object literal may
    // depend on patched prototypes.
    name: "a store into an intrinsic prototype: every unit may read it",
    source: `
const o = {};
Object.prototype.tag = "patched";
const seen = o.tag;
console.log(seen);
`,
    expect: ["world", "world", "world", "world"],
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    // A static member that is changed is read where the program names it: only those units touch the world.
    name: "a polyfill of a static member: only the units that read it touch the world",
    source: `
const o = { n: 1 };
Symbol.polyfilled = Symbol("polyfilled");
const t = typeof Symbol.polyfilled;
const u = typeof Symbol.iterator;
const p = [o];
console.log(t);
`,
    expect: ["pure", "world", "world", "pure", "pure", "world"],
    reorders: [{ order: [0, 2, 1, 3, 4, 5], behavior: "differs" }],
  },
  {
    name: "listing the members of an intrinsic reads every member that was added",
    source: `
Symbol.polyfilled = 1;
const n = Object.keys(Symbol).length;
console.log(n);
`,
    expect: ["world", "world", "world"],
    reorders: [{ order: [1, 0, 2], behavior: "differs" }],
  },
  {
    name: "the in operator reads every member of an intrinsic",
    source: `
Symbol.polyfilled = 1;
const has = "polyfilled" in Symbol;
console.log(has);
`,
    expect: ["world", "world", "world"],
    reorders: [{ order: [1, 0, 2], behavior: "differs" }],
  },
  {
    name: "an accessor defined on Object.prototype runs when a plain object is read",
    source: `
function inspect(options) { return options.missing; }
Object.defineProperty(Object.prototype, "missing", { configurable: true, get() { console.log("getter"); } });
const result = inspect({});
console.log("done");
`,
    expect: ["pure", "world", "world", "world"],
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "Object.assign into an intrinsic prototype",
    source: `
const o = {};
Object.assign(Object.prototype, { tag: "patched" });
const seen = o.tag;
console.log(seen);
`,
    expect: ["world", "world", "world", "world"],
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "the prototype of an intrinsic prototype is replaced",
    source: `
const a = [];
Object.setPrototypeOf(Array.prototype, { tag: "patched" });
const seen = a.tag;
console.log(seen);
`,
    expect: ["world", "world", "world", "world"],
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a bare assignment to an intrinsic global replaces it",
    source: `
Array = class { static isArray() { return "patched"; } };
const r = Array.isArray([]);
console.log(r);
`,
    reorders: [{ order: [1, 0, 2], behavior: "differs" }],
  },
  {
    name: "Function.prototype is an intrinsic: a store into it reaches every function",
    source: `
const f = () => 1;
Function.prototype.tag = "patched";
const seen = f.tag;
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "Reflect.set into an intrinsic prototype patches it",
    source: `
const o = {};
Reflect.set(Object.prototype, "tag", "patched");
const seen = o.tag;
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a patch through the prototype of an intrinsic prototype",
    source: `
Array.prototype.__proto__.tag = "patched";
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [1, 0, 2], behavior: "differs" }],
  },
  {
    name: "a patch through Object.getPrototypeOf of an intrinsic prototype",
    source: `
const o = {};
Object.getPrototypeOf(Array.prototype).tag = "patched";
const seen = o.tag;
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a patch through the prototype of a primitive",
    source: `
const s = "abc";
"x".__proto__.tag = "patched";
const seen = s.tag;
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "__defineGetter__ on an intrinsic prototype patches it",
    source: `
const o = {};
Object.prototype.__defineGetter__("tag", () => "patched");
const seen = o.tag;
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a generator body that patches an intrinsic runs when it is advanced",
    source: `
function* g() { Object.prototype.tag = "patched"; yield 1; }
g().next();
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a loop that needs many rounds gives up the unit: a patch after it is still seen",
    source: `
(() => { let a=0,b=0,c=0,d=0,e=0,f=0,g=0,i=0; while (i++ < 8) { g=f; f=e; e=d; d=c; c=b; b={}; } Object.prototype.tag = "patched"; })();
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [1, 0, 2], behavior: "differs" }],
  },
  {
    name: "a callback of a standard function without a row may patch an intrinsic",
    source: `
Object.groupBy([1], () => { Object.prototype.tag = "patched"; return "k"; });
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [1, 0, 2], behavior: "differs" }],
  },
  {
    name: "super.method() gives up: what this inherits may patch an intrinsic",
    source: `
class A { patcher() { Object.prototype.tag = "patched"; } }
class B extends A { m() { super.patcher(); } }
const b = new B();
b.m();
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs" }],
  },
  {
    name: "a Proxy trap may patch an intrinsic",
    source: `
const p = new Proxy({}, { get() { Object.prototype.tag = "patched"; return 1; } });
p.x;
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a call chain deeper than the analysis follows may patch an intrinsic",
    source: `
function f1() { f2(); }
function f2() { f3(); }
function f3() { f4(); }
function f4() { f5(); }
function f5() { f6(); }
function f6() { f7(); }
function f7() { f8(); }
function f8() { f9(); }
function f9() { Object.prototype.tag = "patched"; }
f1();
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [0, 1, 2, 3, 4, 5, 6, 7, 8, 10, 9, 11], behavior: "differs" }],
  },
  {
    name: "more handlers than the analysis follows: one patches an intrinsic",
    source: `
const fns = [() => 0, () => 1, () => 2, () => 3, () => 4, () => 5, () => 6, () => 7, () => 8, () => 9, () => 10, () => 11, () => 12, () => 13, () => 14, () => 15, () => 16, () => 17, () => 18, () => 19, () => { Object.prototype.tag = "patched"; }];
fns[20]();
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "a chain of .call hops deeper than the analysis follows may patch an intrinsic",
    source: `
function a() { b.call(null); }
function b() { c.call(null); }
function c() { d.call(null); }
function d() { e.call(null); }
function e() { Object.prototype.tag = "patched"; }
a();
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [0, 1, 2, 3, 4, 6, 5, 7], behavior: "differs" }],
  },
  {
    name: "a replaced static member is program code: its reads and writes order against the units that call it",
    source: `
let counter = 0;
Math.max = () => { counter++; return 0; };
const r = Math.max(1, 2);
const c = counter;
console.log(c);
`,
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs" }],
  },
  {
    name: "new Error reads Error.stackTraceLimit",
    source: `
Error.stackTraceLimit = 0;
const e = new Error("x");
const n = e.stack.split("\\n").length;
console.log(n);
`,
    reorders: [{ order: [1, 0, 2, 3], behavior: "differs" }],
  },
  {
    name: "TypeError inherits the statics of Error",
    source: `
Error.tag = "patched";
const seen = typeof TypeError.tag;
console.log(seen);
`,
    reorders: [{ order: [1, 0, 2], behavior: "differs" }],
  },
  {
    name: "parseFloat is Number.parseFloat",
    source: `
Number.parseFloat.tag = "patched";
const seen = typeof parseFloat.tag;
console.log(seen);
`,
    reorders: [{ order: [1, 0, 2], behavior: "differs" }],
  },
  {
    name: "Object.assign runs a getter of its source",
    source: `
const src = { get x() { Object.prototype.tag = "patched"; return 1; } };
const t = Object.assign({}, src);
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "Object.prototype.toString runs a Symbol.toStringTag getter",
    source: `
const o = { get [Symbol.toStringTag]() { Object.prototype.tag = 'patched'; return 'X'; } };
const s = Object.prototype.toString.call(o);
const seen = ({}).tag;
console.log(seen);
`,
    reorders: [{ order: [0, 2, 1, 3], behavior: "differs" }],
  },
  {
    name: "__defineGetter__ on a program object: reading the property runs the getter",
    source: `
const o = { n: 0 };
const target = {};
target.__defineGetter__("x", () => { o.n = 1; return 1; });
const t = target.x;
const seen = o.n;
console.log(seen);
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs" }],
  },
  {
    name: "__defineSetter__ on a program object: assigning the property runs the setter",
    source: `
const o = { n: 0 };
const target = {};
target.__defineSetter__("x", (v) => { o.n = v; });
target.x = 1;
const seen = o.n;
console.log(seen);
`,
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "differs" }],
  },
  {
    name: "a global that names an intrinsic is replaced",
    source: `
globalThis.Array = class { static isArray() { return "patched"; } };
const r = Array.isArray([]);
console.log(r);
`,
    expect: ["world", "world", "world"],
    reorders: [{ order: [1, 0, 2], behavior: "differs" }],
  },
  {
    // `proto[k]` holds the bound function after the first round, so a call of it calls itself: the analysis stops at
    // its depth limit and treats the rest as a call into the world.
    name: "a bound function stored where its target came from calls itself",
    source: `
const proto = { a() { return 1; } };
const inst = {};
for (const k in proto) { proto[k] = proto[k].bind(inst); }
const r = proto.a();
`,
    expect: ["pure", "pure", "world", "world"],
  },
  {
    name: "import.meta is read from the environment",
    source: `
const here = import.meta.url;
const a = 1;
console.log(a);
`,
    expect: ["world", "pure", "world"],
  },
  {
    name: "a function nobody gave the world is out of its reach",
    throwsInNode: true,
    source: `
let state = 0;
function observe() { return state; }
state = 1;
globalThis.notify();
`,
    expect: ["pure", "pure", "writes state", "world writes -"],
  },
];
