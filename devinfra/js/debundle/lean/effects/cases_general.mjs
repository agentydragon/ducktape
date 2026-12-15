// General rules of the effect analysis. One unit per line. Each reorder lists the unit indexes and the expected
// behavior in Node. `translate` must refuse any reorder that changes the output.
export const premises = {};

const c = (name, source, order) => ({ name, source: source.trim() + "\n", reorders: [{ order, behavior: "differs" }] });
const p3 = (name, source, order) => ({ ...c(name, source, order), premises: { noWorldHooks: true } });
const throwingP3 = (name, source, order) => ({ ...p3(name, source, order), throwsInNode: true });
const chain = (n) => Array.from({ length: n }, (_, i) => `const p${i + 1} = Object.create(p${i});`).join("\n");
const getTrap = "get(target, key, receiver) { hits.n += 1; return Reflect.get(target, key, receiver); }";
const proxy = (traps) => `const px = new Proxy(t, { ${traps} });`;

export const cases = [
  // Node can call an inspector at any argument position. Check the footprint under P3
  // too, where reading the captured state is pure. A Boolean result cannot alias an escaped object.
  ...["console.log({ nested: obj });", 'console.info("value %o", obj);'].flatMap((log) =>
    [false, true].map((noWorldHooks) => ({
      name: `Node custom inspection via ${log} (P3 ${noWorldHooks})`,
      premises: { noWorldHooks },
      source: `
const state = { n: 0 };
const obj = { [Symbol.for("nodejs.util.inspect.custom")]() { state.n++; return "hook"; } };
${log}
const seen = state.n === 1;
console.log(seen);
`,
      expect: ["pure", "pure", "world writes obj state", noWorldHooks ? "pure" : "world", "world writes -"],
      reorders: [{ order: [0, 1, 3, 2, 4], behavior: "differs", stdoutDiffers: true }],
    }))
  ),
  p3(
    "a cycle and repeated aliases do not hide an inherited Node inspector",
    `
const state = { n: 0 };
const proto = { [Symbol.for("nodejs.util.inspect.custom")]() { state.n++; return "hook"; } };
const obj = { __proto__: proto };
const root = {};
root.self = root;
root.children = [obj, obj];
console.log(root);
const seen = state.n;
console.log(seen);
`,
    [0, 1, 2, 3, 4, 5, 7, 6, 8]
  ),
  p3(
    "Node inspection reads a nested symbol accessor",
    `
let hits = 0;
const obj = { get [Symbol.for("nodejs.util.inspect.custom")]() { hits++; return () => "hook"; } };
console.log({ nested: obj });
const seen = hits;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "Node can inspect a program object behind an opaque proxy under P3",
    `
let hits = 0;
const obj = { [Symbol.for("nodejs.util.inspect.custom")]() { hits++; return "hook"; } };
const opaque = new Proxy(obj, {});
console.log({ nested: opaque });
const seen = hits;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  ...["inspect() { hits++; }", '[Symbol.for("nodejs.util.inspect.custom")]: 7'].map((member) => ({
    name: `a hook-free cycle containing ${member} stays trace-only`,
    source: `
let hits = 0;
const obj = { n: 1, ${member} };
obj.self = obj;
console.log({ nested: [obj] });
const seen = hits + obj.n;
console.log(seen);
`,
    expect: ["pure", "pure", "writes obj", "world writes -", "pure", "world writes -"],
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "same", accepted: true }],
  })),
  c(
    "a method builds its result through a species constructor that the program assigned",
    `
const o = { n: 0 };
const arr = [1];
arr.constructor = { [Symbol.species]: function () { o.n = 1; return {}; } };
arr.map((x) => x);
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "a static of Array called on a subclass constructs the subclass",
    `
const o = { n: 0 };
class MyArr extends Array { constructor() { super(); o.n++; } }
MyArr.from([1]);
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  ...["filter(Boolean)", "slice()", "splice(0, 1)", "concat([])", "flat()", "flatMap(x => [x])"].map((method) =>
    c(
      `ArraySpeciesCreate in ${method} reads a species getter`,
      `
const hits = { n: 0 };
const arr = [1];
arr.constructor = { get [Symbol.species]() { hits.n++; return Array; } };
arr.${method};
const seen = hits.n;
console.log(seen);
`,
      [0, 1, 2, 4, 3, 5]
    )
  ),
  c(
    "a computed constructor store can redirect map output into an existing object",
    `
const result = { n: 0 };
const arr = [1];
const key = "constructor";
arr[key] = { [Symbol.species]: function () { return result; } };
arr.map(x => x).n = 1;
const seen = result.n;
console.log(seen);
`,
    [0, 1, 2, 3, 5, 4, 6]
  ),
  c(
    "Array.from constructs a borrowed array-like receiver with its length",
    `
const state = { n: 0 };
function Make(n) { state.n = n; }
Array.from.call(Make, { length: 1 });
const seen = state.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  c(
    "Array.of stores its elements in the object returned by the receiver",
    `
const result = [0];
function Make() { return result; }
Array.of.call(Make, 7);
const seen = result[0];
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  {
    name: "default species and a non-constructor static receiver keep fresh array summaries",
    source: `
const arr = [{ n: 1 }];
const a = arr.map(x => x.n);
const b = Array.from.call({}, [2]);
const c = Array.of(3);
console.log(a[0], b[0], c[0]);
`,
    expect: ["pure", "pure", "pure", "pure", "world"],
    reorders: [{ order: [0, 3, 2, 1, 4], behavior: "same", accepted: true }],
  },
  c(
    "Reflect.get runs a getter with another receiver",
    `
const target = { n: 0 };
const src = { get v() { this.n = 1; return 1; } };
Reflect.get(src, "v", target);
console.log(target.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "Reflect.set stores into another receiver",
    `
const o = {};
const target = { n: 0 };
Reflect.set(o, "n", 1, target);
console.log(target.n);
`,
    [0, 1, 3, 2]
  ),
  // callbacks of standard functions: which parameter holds what, and `thisArg`
  c(
    "reduce: the element is the 2nd callback parameter",
    `
const o = { n: 0 };
[o].reduce((a, x) => { x.n = 1; return a; }, 0);
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "reduce: the initial accumulator is the 1st parameter",
    `
const o = { n: 0 };
[1].reduce((a, x) => { a.n = 1; return a; }, o);
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "sort: comparator 2nd parameter",
    `
const o = { n: 0 };
[o, o].sort((a, b) => { b.n = 1; return 0; });
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "thisArg of forEach is ignored",
    `
const o = { n: 0 };
[1].forEach(function () { this.n = 1; }, o);
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "Map.forEach: the key is the 2nd parameter",
    `
const k = { n: 0 };
new Map([[k, 1]]).forEach((v, key) => { key.n = 1; });
console.log(k.n);
`,
    [0, 2, 1]
  ),
  c(
    "Set.forEach: the value is also the 2nd parameter",
    `
const k = { n: 0 };
new Set([k]).forEach((v, v2) => { v2.n = 1; });
console.log(k.n);
`,
    [0, 2, 1]
  ),
  c(
    "a reduce callback reads what the previous call returned",
    `
const o = { n: 0 };
[1, 2].reduce((a, x) => { if (a.deep) a.deep.n = 1; return { deep: o }; }, {});
console.log(o.n);
`,
    [0, 2, 1]
  ),
  // what a standard function returns holds what the real one holds
  c(
    "reduce returns the initial value",
    `
const o = { n: 0 };
const r = [].reduce(() => ({}), o);
r.n = 1;
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "Array.from drops the mapFn results",
    `
const o = { n: 0 };
Array.from([1], () => o).at(0).n = 1;
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "JSON.parse returns the reviver's result",
    `
const o = { n: 0 };
JSON.parse("1", () => o).n = 1;
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "Array.of holds the arguments",
    `
const o = { n: 0 };
Array.of(o).at(0).n = 1;
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "concat holds the argument's elements",
    `
const o = { n: 0 };
[].concat([o]).at(0).n = 1;
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "flat holds the nested elements",
    `
const o = { n: 0 };
[[o], 2].flat().at(0).n = 1;
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "flatMap holds the returned arrays' elements",
    `
const o = { n: 0 };
[1].flatMap(() => [o]).at(0).n = 1;
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "Object.entries entries are [key, value] pairs",
    `
const o = { n: 0 };
Object.entries({ k: o }).at(0).at(1).n = 1;
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "new Map(map): the copy does not hold the values (contentsOf twice)",
    `
const o = { n: 0 };
const m = new Map([["k", o]]);
new Map(m).get("k").n = 1;
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "Object.fromEntries(map)",
    `
const o = { n: 0 };
const m = new Map([["k", o]]);
Object.fromEntries(m).k.n = 1;
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  // descriptor maps of `Object.create` and `Object.defineProperties`
  c(
    "Object.defineProperties accessor",
    `
const o = { n: 0 };
Object.defineProperties({}, { v: { get() { o.n = 1; return 1; } } }).v;
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "Object.create(null, descriptors) accessor",
    `
const o = { n: 0 };
Object.create(null, { v: { get() { o.n = 1; return 1; } } }).v;
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "Object.create(null, descriptors) method",
    `
const o = { n: 0 };
Object.create(null, { f: { value() { o.n = 1; } } }).f();
console.log(o.n);
`,
    [0, 2, 1]
  ),
  // the iterator of a collection: a live view with a cursor, and its helpers
  c(
    "two next() calls on a Map iterator",
    `
const m = new Map([["a", 1], ["b", 2]]);
const it = m.keys();
const x = it.next().value;
const y = [it.next().value];
console.log(x, y);
`,
    [0, 1, 3, 2, 4]
  ),
  c(
    "the iterator is a live view of the Map",
    `
const m = new Map();
const it = m.values();
const o = { n: 0 };
m.set("k", o);
const [first] = [...it];
first.n = 1;
console.log(o.n);
`,
    [0, 1, 2, 3, 4, 6, 5]
  ),
  c(
    "iterator helper map runs its callback when consumed",
    `
const o = { n: 0 };
const m = new Map([["a", 1]]);
const mapped = m.values().map((x) => { o.n++; return x; });
const arr = mapped.toArray();
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "keys().next().value is the key object",
    `
const k = { evicted: false };
const cache = new Map([[k, 1]]);
const oldest = cache.keys().next().value;
oldest.evicted = true;
console.log(k.evicted);
`,
    [0, 1, 2, 4, 3]
  ),
  // spreads: positions after one, `apply`, `new`, and `Object.assign` with many sources
  c(
    "forwarding wrapper (...args) => f(...args)",
    `
const o = { n: 0 };
const f = (a, b) => { b.n = 1; };
const g = (...args) => f(...args);
g(1, o);
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "an argument after a spread shifts left",
    `
const o = { n: 0 };
const f = (a, b, c) => { c.n = 1; };
f(...[1, 2], o);
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "apply with five parameters",
    `
const o = { n: 0 };
const f = (a, b, c, d, e) => { e.n = 1; };
f.apply(null, [1, 2, 3, 4, o]);
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "new C(...args)",
    `
const o = { n: 0 };
class C { constructor(a, b) { b.n = 1; } }
new C(...[1, o]);
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "Object.assign has copy positions for four sources only",
    `
const o = { n: 0 };
Object.assign({}, {}, {}, {}, {}, { get x() { o.n = 1; return 1; } });
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "a parameter past the positions a spread fills",
    `
const o = { n: 0 };
const f = (a, b, c, d, e, g, h, i, j, k, l, m, n, p, q, r, s) => { s.n = 1; };
f(...[1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, o]);
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  // accessors whose key is computed
  c(
    "getter with a computed key",
    `
const o = { n: 0 };
const key = "v";
const g = { get [key]() { o.n = 1; return 1; } };
g.v;
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "setter with a computed key",
    `
const o = { n: 0 };
const key = "v";
const g = { set [key](x) { o.n = x; } };
g.v = 1;
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "class static getter with a computed key",
    `
const o = { n: 0 };
const key = "s";
class K { static get [key]() { o.n = 1; return 1; } }
K.s;
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "getter with a numeric literal key read as a string",
    `
const o = { n: 0 };
const g = { get 1() { o.n = 1; return 1; } };
g["1"];
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  // a class constructor that returns another object
  c(
    "class constructor returns another object",
    `
const shared = { n: 0 };
class K { constructor() { return shared; } }
new K().n = 1;
console.log(shared.n);
`,
    [0, 1, 3, 2]
  ),
  // where the language converts a key or an element to a string
  c(
    "o[key] = v converts key",
    `
const log = { n: 0 };
const key = { toString() { log.n = 1; return "k"; } };
const t = {};
t[key] = 1;
console.log(log.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "{ [key]: v } converts key",
    `
const log = { n: 0 };
const key = { toString() { log.n = 1; return "k"; } };
const t = { [key]: 1 };
console.log(log.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "delete o[key] converts key",
    `
const log = { n: 0 };
const key = { toString() { log.n = 1; return "k"; } };
const t = { k: 1 };
delete t[key];
console.log(log.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "class { [key]() {} } converts key",
    `
const log = { n: 0 };
const key = { toString() { log.n = 1; return "k"; } };
class K { [key]() {} }
console.log(log.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "const { [key]: x } = o converts key",
    `
const log = { n: 0 };
const key = { toString() { log.n = 1; return "k"; } };
const { [key]: x } = { k: 1 };
console.log(log.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "sort() without comparator converts the elements",
    `
const log = { n: 0 };
const a = { toString() { log.n = 1; return "a"; } };
const arr = [a, { toString() { return "b"; } }];
arr.sort();
console.log(log.n);
`,
    [0, 1, 2, 4, 3]
  ),
  // an async function that returns a thenable: its `then` runs when the promise is resolved
  c(
    "async function returns a thenable",
    `
const log = [];
const t1 = { then(r) { log.push("t1"); r(1); } };
const t2 = { then(r) { log.push("t2"); r(2); } };
async function a() { return t1; }
async function b() { return t2; }
a();
b();
Promise.resolve().then(() => console.log(log.join()));
`,
    [0, 1, 2, 3, 4, 6, 5, 7]
  ),
  // `x.constructor` of an instance of a class or a function of the program
  c(
    "inst.constructor reads class statics",
    `
let inst;
class C {}
inst = new C();
C.x = 5;
const r = inst.constructor.x;
console.log(r);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  c(
    "inst.constructor reads the properties of a function",
    `
let inst;
function F() {}
inst = new F();
F.x = 5;
const r = inst.constructor.x;
console.log(r);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  // a prototype chain of 11 objects: nothing may be lost at the analysis's depth limit
  c(
    "method 11 prototypes up",
    `
const o = { n: 0 };
const p0 = { m() { o.n = 1; } };
${chain(11)}
p11.m();
console.log(o.n);
`,
    [...Array(13).keys(), 14, 13]
  ),
  c(
    "getter 11 prototypes up",
    `
const o = { n: 0 };
const p0 = { get g() { o.n = 1; return 1; } };
${chain(11)}
p11.g;
console.log(o.n);
`,
    [...Array(13).keys(), 14, 13]
  ),
  // a standard function calls a method of its receiver or argument through a protocol
  c(
    "RegExp.prototype.test calls an own exec",
    `
const o = { n: 0 };
const re = /x/;
re.exec = function () { o.n = 1; return null; };
re.test("abc");
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "String(array) calls an own join",
    `
const o = { n: 0 };
const arr = [1];
arr.join = function () { o.n = 1; return "x"; };
String(arr);
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "spreading an array with an own Symbol.iterator",
    `
const o = { n: 0 };
const arr = [1, 2];
arr[Symbol.iterator] = function () { o.n = 1; return [][Symbol.iterator](); };
[...arr];
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "Symbol.replace receives the replacement",
    `
const o = { n: 0 };
const sep = { [Symbol.replace](s, r) { r.n = 1; return "x"; } };
"abc".replace(sep, o);
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "Symbol.hasInstance receives the operand",
    `
const o = { n: 0 };
class Odd { static [Symbol.hasInstance](x) { x.n = 1; return true; } }
o instanceof Odd;
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "Object.prototype.toLocaleString calls toString",
    `
const o = { n: 0 };
const x = { toString() { o.n = 1; return "x"; } };
x.toLocaleString();
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "Error.prototype.toString reads name",
    `
const o = { n: 0 };
const x = { get name() { o.n = 1; return "N"; } };
Error.prototype.toString.call(x);
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "new Error(m, options) reads the cause getter",
    `
const o = { n: 0 };
new Error("m", { get cause() { o.n = 1; return 1; } });
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "Intl.NumberFormat reads option getters",
    `
const o = { n: 0 };
new Intl.NumberFormat("en", { get style() { o.n = 1; return "decimal"; } });
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "a Map with an own toString in a template literal",
    `
const o = { n: 0 };
const m = new Map();
m.toString = () => { o.n = 1; return "m"; };
\`\${m}\`;
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "String.raw reads a getter two levels into its argument",
    `
const o = { n: 0 };
String.raw({ raw: { get length() { o.n = 1; return 0; } } });
console.log(o.n);
`,
    [0, 2, 1]
  ),
  // a pattern with the sticky or global flag writes its `lastIndex`
  c(
    "sticky match writes lastIndex",
    `
const re = /a/y;
"aa".match(re);
console.log(re.lastIndex);
`,
    [0, 2, 1]
  ),
  c(
    "global replace resets lastIndex",
    `
const re = /a/g;
re.lastIndex = 3;
"aaa".replace(re, "b");
console.log(re.lastIndex);
`,
    [0, 1, 3, 2]
  ),
  // `arguments` inside an arrow function is the enclosing function's
  {
    // precision: `arguments` is a binding of the function, so two calls that only read it commute
    name: "two calls that read their own arguments commute",
    source: `
const a = { n: 0 };
const b = { n: 0 };
const first = function () { return arguments[0]; };
const x = first(a);
const y = first(b);
console.log(x === a, y === b);
`.trimStart(),
    reorders: [{ order: [0, 1, 2, 4, 3, 5], behavior: "same", accepted: true }],
  },
  c(
    "arguments inside an arrow function",
    `
const o = { n: 0 };
function outer() { return (() => { const [first] = arguments; return first; })(); }
outer(o).n = 1;
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "arrow forwards the enclosing function's arguments",
    `
const o = { n: 0 };
function target(a) { a.n = 1; }
function wrapper() { return (() => target.apply(null, arguments))(); }
wrapper(o);
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  // a call is run again unless the heap and the throws it left are known: the call memo replays only a run that grew nothing
  c(
    "memo: a replayed call drops the value it throws",
    `
const shared = { n: 0 };
function f(b) { if (b) throw shared; }
f(false);
try { f(true); } catch (e) { e.n = 1; }
console.log(shared.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "memo: a second identical call is replayed, not run, and would move the value one hop further",
    `
const o = { n: 0 };
const s = { p: undefined, q: undefined, adv() { this.q = this.p; this.p = o; } };
s.adv();
s.adv();
s.q.n = 1;
console.log(o.n);
`,
    [0, 1, 2, 3, 5, 4]
  ),
  c(
    "memo: a loop ends after one pass because the replayed call changes nothing",
    `
const o = { n: 0 };
const s = { p: undefined, q: undefined, adv() { this.q = this.p; this.p = o; } };
for (let i = 0; i < 2; i++) s.adv();
s.q.n = 1;
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  // a named read of an array or a collection finds what was stored without a name: under a computed key, by `defineProperty`
  c(
    "array: a value stored under a computed key is not found by a named read",
    `
const o = { n: 0 };
const arr = [];
arr["fo" + "o"] = o;
arr.foo.n = 1;
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "array: a function stored under a computed key is not called by a named call",
    `
const o = { n: 0 };
const arr = [];
arr["fo" + "o"] = () => { o.n = 1; };
arr.foo();
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "Map instance: a value stored under a computed key, read by name",
    `
const o = { n: 0 };
const m = new Map();
m["fo" + "o"] = o;
m.foo.n = 1;
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "array: Object.defineProperty value, read by name",
    `
const o = { n: 0 };
const arr = [];
Object.defineProperty(arr, "x", { value: o });
arr.x.n = 1;
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "array: a numeric literal key that is no index, read as a string",
    `
const o = { n: 0 };
const arr = [];
arr[-1] = o;
arr["-1"].n = 1;
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  // hooks of arrays and collections: installed by `Object.assign` or found on a replaced prototype
  c(
    "array: an own Symbol.iterator installed by Object.assign, then a spread",
    `
const o = { n: 0 };
const arr = [1];
Object.assign(arr, { [Symbol.iterator]() { o.n = 1; return [][Symbol.iterator](); } });
[...arr];
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "array: a toString found on a replaced prototype, converted by a template",
    `
const o = { n: 0 };
const arr = [1];
Object.setPrototypeOf(arr, { toString() { o.n = 1; return "x"; } });
\`\${arr}\`;
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "Map instance: a Symbol.iterator found on a replaced prototype, then a spread",
    `
const o = { n: 0 };
const m = new Map([[1, 2]]);
Object.setPrototypeOf(m, { [Symbol.iterator]() { o.n = 1; return [][Symbol.iterator](); } });
[...m];
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  // the fields of a derived class are initialized once `super()` has returned
  c(
    "derived field initializer reads a field that the parent set",
    `
const o = { n: 0 };
class P { y = o; }
class D extends P { x = this.y; }
new D().x.n = 1;
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  // static fields and static blocks run after every method of the class is defined
  c(
    "static field calls a static method that is defined later in the body",
    `
const o = { n: 0 };
class A { static x = A.m(); static m() { o.n = 1; } }
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "static block calls a static method that is defined later in the body",
    `
const o = { n: 0 };
class A { static { A.m(); } static m() { o.n = 1; } }
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "static field calls this.m() for a method that is defined later",
    `
const o = { n: 0 };
class A { static x = this.m(); static m() { o.n = 1; } }
console.log(o.n);
`,
    [0, 2, 1]
  ),
  // a parent constructor that returns an object makes it `this`
  c(
    "a parent constructor returns an object; the derived class has no constructor",
    `
const o = { n: 0 };
class P { constructor() { return o; } }
class D extends P {}
new D().n = 1;
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "a derived constructor writes this after super() returned an object",
    `
const o = { n: 0 };
class P { constructor() { return o; } }
class D extends P { constructor() { super(); this.n = 1; } }
new D();
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "the parent is a function that returns an object",
    `
const o = { n: 0 };
function Base() { return o; }
class D extends Base {}
new D().n = 1;
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  // parameter defaults do not see what the body declares
  c(
    "a parameter default names an outer variable that the body redeclares",
    `
const o = { n: 0 };
function f(a = o) { var o; a.n = 1; }
f();
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "a parameter default calls an outer function that the body redeclares",
    `
const o = { n: 0 };
function g() { return o; }
function f(a = g()) { function g() { return {}; } a.n = 1; }
f();
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  // function declarations in a `switch` case
  c(
    "a function declaration in a switch case is never bound",
    `
const o = { n: 0 };
switch (1) { case 1: g(); function g() { o.n = 1; } }
console.log(o.n);
`,
    [0, 2, 1]
  ),
  c(
    "a function declared in a switch case, stored and called later",
    `
const o = { n: 0 };
const reg = {};
switch (1) { case 1: reg.f = g; function g() { o.n = 1; } }
reg.f();
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  // `super(…)` into a standard constructor builds the instance
  c(
    "class extends Map: the entries given to super are not held by the instance",
    `
const o = { n: 0 };
class M extends Map {}
new M([["k", o]]).get("k").n = 1;
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  c(
    "class extends Set: the items given to super are not held by the instance",
    `
const o = { n: 0 };
class S extends Set {}
new S([o]).forEach((x) => { x.n = 1; });
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  // closures made at one site with different `this`, bound targets or arguments
  c(
    "bound functions of one site: the second bind replaces the first",
    `
const o = { n: 0 };
function setN() { this.n = 1; }
const bs = [setN.bind(o), setN.bind({})];
bs.shift()();
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "bound functions of one site with different arguments",
    `
const o = { n: 0 };
function setN(t) { t.n = 1; }
const bs = [setN.bind(null, o), setN.bind(null, {})];
bs.shift()();
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  c(
    "arrows of one site made with different this: the second replaces the first",
    `
const o = { n: 0 };
function mk() { return () => { this.n = 1; }; }
const fs = [mk.call(o), mk.call({})];
fs.shift()();
console.log(o.n);
`,
    [0, 1, 2, 4, 3]
  ),
  // a standard function used as a conversion hook or an accessor does what its row says
  c(
    "valueOf is a standard function that mutates its receiver",
    `
const t = { 0: "a", length: 1, valueOf: Array.prototype.shift };
t * 1;
console.log(t.length);
`,
    [0, 2, 1]
  ),
  c(
    "a getter is a standard function that mutates its receiver",
    `
const t = { 0: "a", length: 1 };
Object.defineProperty(t, "x", { get: Array.prototype.pop });
t.x;
console.log(t.length);
`,
    [0, 1, 3, 2]
  ),
  // a member access inside an optional chain or parentheses: `delete`, a call, a tag and the patches read off code that is not run
  p3(
    "delete n?.[b] deletes a property of n",
    `
let n = true ? { a: 1, b: "s" } : null;
delete n?.["b"];
const seen = n.b;
console.log(seen);
`,
    [0, 2, 1, 3]
  ),
  p3(
    "delete n?.inner?.x deletes a property of n.inner",
    `
let n = true ? { inner: { x: 1 } } : null;
delete n?.inner?.x;
const seen = n.inner.x;
console.log(seen);
`,
    [0, 2, 1, 3]
  ),
  p3(
    "delete n?.b inside a function that is called",
    `
const n = { b: "s" };
function drop() { delete n?.b; }
drop();
const seen = n.b;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "delete n?.b inside a static getter that is read",
    `
const n = { b: "s" };
class C { static get g() { delete n?.b; return 1; } }
const x = C.g;
const seen = n.b;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "a tag through an optional chain is called with its object as this",
    `
const n = { c: 0, tag() { this.c = 1; } };
(n?.tag)\`\`;
const seen = n.c;
console.log(seen);
`,
    [0, 2, 1, 3]
  ),
  p3(
    "the computed key of a tag is evaluated",
    `
const o = { c: 0 };
const n = { tag() {} };
n[(o.c = 1, "tag")]\`\`;
const seen = o.c;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "the computed key of a callee is converted to a key",
    `
const o = { c: 0 };
const key = { toString() { o.c = 1; return "m"; } };
const n = { m() {} };
n[key]();
const seen = o.c;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "delete Math?.max patches an intrinsic",
    `
delete Math?.max;
const kind = typeof Math.max;
console.log(kind);
`,
    [1, 0, 2]
  ),
  p3(
    "delete Math?.max in a generator body that is not run here",
    `
const it = (function* () { delete Math?.max; yield 1; })();
it.next();
const kind = typeof Math.max;
console.log(kind);
`,
    [0, 2, 1, 3]
  ),
  p3(
    "Reflect?.deleteProperty of an intrinsic in a generator body",
    `
const it = (function* () { (Reflect?.deleteProperty)(Math, "max"); yield 1; })();
it.next();
const kind = typeof Math.max;
console.log(kind);
`,
    [0, 2, 1, 3]
  ),
  // what a standard function returns is an object of the right kind: `Array(n)` an array, `new String(s)` an object, and `JSON.parse` anything
  p3(
    "forEach of new Array(1).fill(7) runs a callback that writes o",
    `
const o = { n: 0 };
const a = new Array(1).fill(7);
a.forEach(() => { o.n++; });
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "Array(2).fill(o) stores o, and a write through the array writes o",
    `
const o = { n: 0 };
const a = Array(2).fill(o);
a[0].n = 1;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "Array.apply(null, Array(2)) is an array: map runs its callback",
    `
const o = { n: 0 };
Array.apply(null, Array(2)).map(() => { o.n++; });
const seen = o.n;
console.log(seen);
`,
    [0, 2, 1, 3]
  ),
  p3(
    "for-of over Array(2).fill(o) yields o",
    `
const o = { n: 0 };
for (const x of Array(2).fill(o)) x.n = 1;
const seen = o.n;
console.log(seen);
`,
    [0, 2, 1, 3]
  ),
  p3(
    "JSON.parse of an array is an array: forEach runs its callback",
    `
const o = { n: 0 };
const parsed = JSON.parse("[1, 2]");
parsed.forEach(() => { o.n++; });
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "JSON.parse holds what its reviver returned, at any depth",
    `
const o = { n: 0 };
const parsed = JSON.parse('{"a":{"b":1}}', (k, v) => (k === "b" ? o : v));
parsed.a.b.n = 1;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "the reviver of JSON.parse gets what it returned for a member",
    `
const o = { n: 0 };
JSON.parse('{"a":{"b":1}}', (k, v) => { if (k === "b") return o; if (k === "a") v.b.n = 1; return v; });
const seen = o.n;
console.log(seen);
`,
    [0, 2, 1, 3]
  ),
  p3(
    "new String is an object that holds what is stored in it",
    `
const o = { n: 0 };
const s = new String("a");
s.held = o;
s.held.n = 1;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "new Number is an object: a method stored in it is called",
    `
const o = { n: 0 };
const boxed = new Number(1);
boxed.bump = () => { o.n++; };
boxed.bump();
const seen = o.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "Object(1) is an object: a method stored in it is called",
    `
const o = { n: 0 };
const boxed = Object(1);
boxed.bump = () => { o.n++; };
boxed.bump();
const seen = o.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  // iterators: the helpers of the iterator of a collection run their callbacks, at once or when the result is consumed, and the
  // entries of a collection are pairs
  p3(
    "toArray of an iterator helper runs the callback of map",
    `
const o = { n: 0 };
const mapped = new Map([["k", 1]]).values().map((x) => { o.n++; return x; });
mapped.toArray();
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "next of an iterator helper runs the callback of map",
    `
const o = { n: 0 };
const mapped = new Map([["k", 1]]).values().map((x) => { o.n++; return x; });
mapped.next();
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "a spread of an iterator helper runs the callback of map",
    `
const o = { n: 0 };
const mapped = new Set([1]).values().map((x) => { o.n++; return x; });
[...mapped];
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "for-of over an iterator helper runs the callback of filter",
    `
const o = { n: 0 };
const kept = new Set([1]).values().filter((x) => { o.n++; return true; });
for (const x of kept) {}
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "some of a Set iterator runs its callback at once",
    `
const o = { n: 0 };
new Set([1]).values().some(() => { o.n++; return true; });
const seen = o.n;
console.log(seen);
`,
    [0, 2, 1, 3]
  ),
  p3(
    "reduce of a Map iterator runs its callback at once",
    `
const o = { n: 0 };
new Map([["k", 1]]).keys().reduce((a) => { o.n++; return a; }, 0);
const seen = o.n;
console.log(seen);
`,
    [0, 2, 1, 3]
  ),
  p3(
    "a helper of the iterator of matchAll runs its callback when it is consumed",
    `
const o = { n: 0 };
const mapped = "ab".matchAll(/a/g).map((x) => { o.n++; return x; });
[...mapped];
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "next of the entries of a Map yields a pair that holds the value",
    `
const o = { n: 0 };
const m = new Map([["k", o]]);
m.entries().next().value[1].n = 1;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "a spread of a Map yields pairs that hold the values",
    `
const o = { n: 0 };
const m = new Map([["k", o]]);
[...m][0][1].n = 1;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "Array.from of a Map yields pairs that hold the values",
    `
const o = { n: 0 };
const m = new Map([["k", o]]);
Array.from(m)[0][1].n = 1;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "the entries of a Set are pairs that hold the element",
    `
const o = { n: 0 };
const s = new Set([o]);
Array.from(s.entries())[0][1].n = 1;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "for-of over a Map with a plain loop variable",
    `
const o = { n: 0 };
const m = new Map([["k", o]]);
for (const pair of m) pair[1].n = 1;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "a Set made from a Map holds pairs",
    `
const o = { n: 0 };
const m = new Map([["k", o]]);
const s = new Set(m);
s.forEach((pair) => { pair[1].n = 1; });
const seen = o.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "the map function of Array.from gets the pairs of a Map",
    `
const o = { n: 0 };
const m = new Map([["k", o]]);
Array.from(m, (pair) => { pair[1].n = 1; });
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  // limits of the analysis that are passed: a prototype chain longer than is followed, arrays nested deeper than `flat` looked
  p3(
    "a getter 11 prototypes up writes o",
    `
const o = { n: 0 };
const p0 = { get g() { o.n = 1; return 1; } };
${chain(11)}
p11.g;
console.log(o.n);
`,
    [...Array(13).keys(), 14, 13]
  ),
  p3(
    "a getter 11 prototypes up writes o, and a pure reader of o follows",
    `
const o = { n: 0 };
const p0 = { get g() { o.n = 1; return 1; } };
${chain(11)}
p11.g;
const seen = o.n;
console.log(seen);
`,
    [...Array(13).keys(), 14, 13, 15]
  ),
  p3(
    "a toString 12 prototypes up runs in a template literal",
    `
const o = { n: 0 };
const p0 = { toString() { o.n = 1; return "s"; } };
${chain(12)}
\`\${p12}\`;
console.log(o.n);
`,
    [...Array(14).keys(), 15, 14]
  ),
  p3(
    "a valueOf 12 prototypes up runs in an addition",
    `
const o = { n: 0 };
const p0 = { valueOf() { o.n = 1; return 1; } };
${chain(12)}
p12 + 1;
console.log(o.n);
`,
    [...Array(14).keys(), 15, 14]
  ),
  p3(
    "flat(Infinity) reaches an element seven arrays deep",
    `
const o = { n: 0 };
const flat = [[[[[[[o], 1], 2, 2], 3, 3, 3], 4, 4, 4, 4], 5, 5, 5, 5, 5], 6, 6, 6, 6, 6, 6].flat(Infinity);
flat[0].n = 1;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  // a standard function used as a conversion hook or as a protocol method reaches itself: the analysis ran out of stack on these
  p3(
    "an array that holds itself and has a toString is converted",
    `
const o = { n: 0 };
const a = [];
a.push(a);
a.toString = function () { o.n++; return ""; };
\`\${a}\`;
console.log(o.n);
`,
    [0, 1, 2, 3, 5, 4]
  ),
  p3(
    "an array that holds itself and a function under a computed key is joined",
    `
const o = { n: 0 };
const a = [{ toString() { o.n++; return ""; } }];
a.push(a);
a[Symbol.for("tag")] = () => 1;
a.join();
console.log(o.n);
`,
    [0, 1, 2, 3, 5, 4]
  ),
  p3(
    "exec is RegExp.prototype.test: the protocol calls itself",
    `
const o = { n: 0 };
const r = { exec: RegExp.prototype.test, get lastIndex() { o.n++; return 0; } };
try { RegExp.prototype.test.call(r, "x"); } catch { r.lastIndex; }
console.log(o.n);
`,
    [0, 1, 3, 2]
  ),
  p3(
    "a class kept in an array that a loop writes through a member target",
    `
const a0 = Array.of(false ? 2147483647 : 5, 2147483647 + 5);
L1: { for (a0[0] of [7 & 10, a0.reduce((l46, l47) => l47, 0)]) { class L48 { constructor(p66, p67) { [a0[0], p66, a0[0]] = [\`plain\`.indexOf("\\u{1F600}"), this.f, a0[Math.abs(this.f | 0) % a0.length]]; } static ["m" + 51](p52, p53) {} } const l68 = new L48(L48.m51(4294967296, L48.s49), true ? L48.s49 : L48.s50); [l68.f = Object.entries(l68).reduce((l69, [l70, l71]) => l71, L48.s50), a0[0], l68.g = Math.min(4294967296, 1)] = [ L48.s49 >>> (1e-2 & 7), new L48(0, 1_000).g, undefined, ]; } a0.unshift(...[1.5 || 4294967296, a0.length]); }
`,
    [1, 0]
  ),
  // a value the world made: a `Proxy` with a handler of the program, an object of the program that came back, an instance
  // the world made of a class of the program. A read, a conversion and a query of one run code of the program
  p3(
    "get trap: a log of a field of the proxy",
    `
const hits = { n: 0 };
const t = { f: 1 };
const px = new Proxy(t, { get(target, key, receiver) { hits.n += 1; return Reflect.get(target, key, receiver); } });
console.log(px.f);
const seen = hits.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "get trap: a pure read of a field of the proxy",
    `
const hits = { n: 0 };
const t = { f: 1 };
const px = new Proxy(t, { get(target, key, receiver) { hits.n += 1; return Reflect.get(target, key, receiver); } });
const x = px.f;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "has trap: key in proxy",
    `
const hits = { n: 0 };
const t = { f: 1 };
const px = new Proxy(t, { has(target, key) { hits.n += 3; return Reflect.has(target, key); } });
const x = "f" in px;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "ownKeys trap: Object.keys of the proxy",
    `
const hits = { n: 0 };
const t = { f: 1 };
const px = new Proxy(t, { ownKeys(target) { hits.n += 5; return Reflect.ownKeys(target); } });
const x = Object.keys(px).length;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "getOwnPropertyDescriptor trap",
    `
const hits = { n: 0 };
const t = { f: 1 };
const px = new Proxy(t, { getOwnPropertyDescriptor(target, key) { hits.n += 6; return Reflect.getOwnPropertyDescriptor(target, key); } });
const x = Object.getOwnPropertyDescriptor(px, "f").value;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "getPrototypeOf trap: instanceof",
    `
const hits = { n: 0 };
const t = { f: 1 };
const px = new Proxy(t, { getPrototypeOf(target) { hits.n += 8; return Reflect.getPrototypeOf(target); } });
const x = px instanceof Object;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "get trap: a template literal of a field of the proxy",
    `
const hits = { n: 0 };
const t = { f: 1 };
const px = new Proxy(t, { get(target, key, receiver) { hits.n += 1; return Reflect.get(target, key, receiver); } });
const x = \`\${px.f}\`;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "get trap: spread of the proxy",
    `
const hits = { n: 0 };
const t = { f: 1 };
const px = new Proxy(t, { get(target, key, receiver) { hits.n += 1; return Reflect.get(target, key, receiver); } });
const x = { ...px }.f;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  // a proxy made in other ways
  p3(
    "Proxy.revocable: a read runs the get trap",
    `
const hits = { n: 0 };
const t = { f: 1 };
const { proxy: px } = Proxy.revocable(t, { ${getTrap} });
const x = px.f;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "Reflect.construct(Proxy): a read runs the get trap",
    `
const hits = { n: 0 };
const t = { f: 1 };
const px = Reflect.construct(Proxy, [t, { ${getTrap} }]);
const x = px.f;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "globalThis.Proxy: a read runs the get trap",
    `
const hits = { n: 0 };
const t = { f: 1 };
const px = new globalThis.Proxy(t, { ${getTrap} });
const x = px.f;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "a proxy made in a generator body, which is not run here",
    `
const hits = { n: 0 };
const t = { f: 1 };
const px = (function* () { yield new Proxy(t, { ${getTrap} }); })().next().value;
const x = px.f;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  // the trap writes a variable: wrong also without premise P3
  {
    ...c(
      "the get trap assigns a variable (premise P3 off)",
      `
let count = 0;
const t = { f: 1 };
const px = new Proxy(t, { get(target, key) { count += 1; return target[key]; } });
const x = px.f;
const seen = count;
console.log(seen, x);
`,
      [0, 1, 2, 4, 3, 5]
    ),
    premises: {},
  },
  // other operations on a proxy
  p3(
    "for-in over a proxy runs the ownKeys trap",
    `
const hits = { n: 0 };
const t = { f: 1 };
${proxy("ownKeys(target) { hits.n += 5; return Reflect.ownKeys(target); }")}
for (const k in px) {}
const seen = hits.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "hasOwnProperty.call on a proxy runs the getOwnPropertyDescriptor trap",
    `
const hits = { n: 0 };
const t = { f: 1 };
${proxy("getOwnPropertyDescriptor(target, key) { hits.n += 6; return Reflect.getOwnPropertyDescriptor(target, key); }")}
const x = Object.prototype.hasOwnProperty.call(px, "f");
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "Object.getPrototypeOf of a proxy runs the getPrototypeOf trap",
    `
const hits = { n: 0 };
const t = { f: 1 };
${proxy("getPrototypeOf(target) { hits.n += 8; return Reflect.getPrototypeOf(target); }")}
const x = Object.getPrototypeOf(px) === Object.prototype;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "Object.isExtensible of a proxy runs the isExtensible trap",
    `
const hits = { n: 0 };
const t = { f: 1 };
${proxy("isExtensible(target) { hits.n += 2; return Reflect.isExtensible(target); }")}
const x = Object.isExtensible(px);
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "await of a proxy reads then through the get trap",
    `
const hits = { n: 0 };
const t = { f: 1 };
${proxy(getTrap)}
(async () => { await px; })();
const seen = hits.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "a proxy read through an object that holds it",
    `
const hits = { n: 0 };
const t = { f: 1 };
const box = { px: new Proxy(t, { ${getTrap} }) };
const x = box.px.f;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  // an object the program made, with an accessor or a hook, comes back from the world
  p3(
    "an object with a getter comes back from the world",
    `
const o = { n: 0 };
const obj = { get g() { o.n++; return 1; } };
const same = [obj].values().next().value;
same.g;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "an object with a toString comes back from the world",
    `
const o = { n: 0 };
const obj = { toString() { o.n++; return "s"; } };
const same = [obj].values().next().value;
\`\${same}\`;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "Reflect.construct of a class with a getter",
    `
const o = { n: 0 };
class C { get g() { o.n++; return 1; } }
const made = Reflect.construct(C, []);
made.g;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "a generator object inherits a toString from the prototype of its function",
    `
const o = { n: 0 };
function* gen() { yield 1; }
gen.prototype.toString = function () { o.n++; return "s"; };
const it = gen();
\`\${it}\`;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 2, 3, 5, 4, 6]
  ),
  p3(
    "a function of the program comes back from the world and is a toString",
    `
const o = { n: 0 };
function bump() { o.n++; return "s"; }
const same = [bump].values().next().value;
const obj = { toString: same };
\`\${obj}\`;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 2, 3, 5, 4, 6]
  ),
  p3(
    "in on a value from the world that is an object with a has trap",
    `
const hits = { n: 0 };
const t = { f: 1 };
const box = [new Proxy(t, { has(target, key) { hits.n += 3; return Reflect.has(target, key); } })];
const x = "f" in box[0];
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  // an object that inherits from a proxy
  p3(
    "a store into an object that inherits from a proxy runs the set trap",
    `
const hits = { n: 0 };
const base = new Proxy({}, { set(target, key, value, receiver) { hits.n += 1; return Reflect.set(target, key, value, receiver); } });
const obj = Object.create(base);
obj.x = 1;
const seen = hits.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "in on an object that inherits from a proxy runs the has trap",
    `
const hits = { n: 0 };
const base = new Proxy({}, { has(target, key) { hits.n += 3; return Reflect.has(target, key); } });
const obj = Object.create(base);
const x = "f" in obj;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "for-in over an object that inherits from a proxy runs the ownKeys trap",
    `
const hits = { n: 0 };
const base = new Proxy({}, { ownKeys(target) { hits.n += 5; return Reflect.ownKeys(target); } });
const obj = Object.create(base);
for (const k in obj) {}
const seen = hits.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "instanceof on an object that inherits from a proxy runs the getPrototypeOf trap",
    `
const hits = { n: 0 };
const base = new Proxy({}, { getPrototypeOf(target) { hits.n += 8; return Reflect.getPrototypeOf(target); } });
const obj = Object.create(base);
const x = obj instanceof Array;
const seen = hits.n;
console.log(seen, x);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "a conversion of an object that inherits from a proxy runs the get trap",
    `
const hits = { n: 0 };
const base = new Proxy({}, { get(target, key) { hits.n += 1; return key === Symbol.toPrimitive ? () => "s" : undefined; } });
const obj = Object.create(base);
\`\${obj}\`;
const seen = hits.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "a spread of an array whose prototype is a proxy runs the get trap",
    `
const hits = { n: 0 };
const base = new Proxy(Array.prototype, { get(target, key, receiver) { hits.n += 1; return Reflect.get(target, key, receiver); } });
const arr = Object.setPrototypeOf([1], base);
[...arr];
const seen = hits.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  // what a catch binds
  p3(
    "an exception the world passes on is an object of the program with a getter",
    `
const o = { n: 0 };
const obj = { get g() { o.n++; return 1; } };
let saved; try { [1].values().forEach(() => { throw obj; }); } catch (e) { saved = e; }
saved.g;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  p3(
    "Array.from of an object that inherits from a proxy reads Symbol.iterator through the get trap",
    `
const hits = { n: 0 };
const base = new Proxy({}, { get(target, key) { hits.n += 1; return undefined; } });
const obj = Object.create(base);
Array.from(obj);
const seen = hits.n;
console.log(seen);
`,
    [0, 1, 2, 4, 3, 5]
  ),
  // premise P3 off: the world may add a conversion hook to an object it holds
  {
    ...c(
      "a conversion of an object the world holds runs a hook the world added (premise P3 off)",
      `
import { hook } from "%VENDOR%";
let count = 0;
const obj = {};
globalThis.__cb = () => { count += 1; };
hook(obj);
\`\${obj}\`;
const seen = count;
console.log(seen);
`,
      [0, 1, 2, 3, 4, 6, 5, 7]
    ),
    premises: {},
  },
  // unknown code writes the imports: a binding of another module changes when that module's code runs
  p3(
    "a binding of a module outside the tree changes when the world's code runs",
    `
import { count, bump } from "%VENDOR%";
bump();
const fresh = count === 0;
console.log(fresh);
`,
    [0, 2, 1, 3]
  ),
  p3(
    "reduce returns what its callback returned",
    `
const o = { n: 0 };
const last = [1, 2].reduce(() => o);
last.n = 1;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  p3(
    "Object.assign stores what a later source holds",
    `
const o = { n: 0 };
const target = Object.assign({}, {}, { held: o });
target.held.n = 1;
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  // a search with a receiver that is not an array reads it through its getters
  p3(
    "Array.prototype.includes on an array-like reads length",
    `
const o = { n: 0 };
const like = { get length() { o.n++; return 0; } };
Array.prototype.includes.call(like, 1);
const seen = o.n;
console.log(seen);
`,
    [0, 1, 3, 2, 4]
  ),
  // a `throw` that is reached may end the evaluation: it is unknown code, so it keeps its place among the effects and
  // among the declarations that the world can still see afterwards
  throwingP3(
    "a guard that throws stays after the effect before it",
    `
const root = 0;
console.log("before");
if (!root) throw new Error("no root");
`,
    [0, 2, 1]
  ),
  throwingP3(
    "a call of a function that throws stays after the effect before it",
    `
function invariant(c) { if (!c) throw new Error("stop"); }
const root = 0;
console.log("before");
invariant(root);
`,
    [0, 1, 3, 2]
  ),
  throwingP3(
    "a declaration that an escaped callback reads does not cross a throw",
    `
const hold = { f: null };
process.on("exit", () => { let v; try { v = late; } catch { v = "not yet"; } console.log(v); });
if (!hold.f) throw new Error("stop");
const late = 1;
`,
    [0, 1, 3, 2]
  ),
  // the same call is caught in one place and not in another
  throwingP3(
    "a call that throws, first under a try and then outside one",
    `
function fail(c) { if (!c) throw new Error("stop"); }
function check(c) { fail(c); }
try { check(0); } catch (e) {}
console.log("before");
check(0);
`,
    [0, 1, 2, 4, 3]
  ),
  {
    // precision: a `throw` that a `catch` around it takes does not end the evaluation, here or in a function it calls
    name: "a throw that a catch takes is not an effect",
    premises: { noWorldHooks: true },
    source: `
function fail() { throw new Error("stop"); }
let caught = 0;
try { fail(); } catch (e) { caught = 1; }
const n = 2;
console.log(caught, n);
`.trimStart(),
    reorders: [{ order: [0, 1, 3, 2, 4], behavior: "same", accepted: true }],
  },
  {
    // precision: the `prototype` of a class is not writable, so an instance of an exported class does not inherit from the world
    name: "an instance of an exported class is made without unknown code",
    source: `
export class Point { constructor() { this.x = 1; } }
const made = new Point();
const kind = typeof Point;
console.log(made.x, kind);
`.trimStart(),
    reorders: [{ order: [0, 2, 1, 3], behavior: "same", accepted: true }],
  },
];
