import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";

const dir = mkdtempSync(path.join(process.env.TEST_TMPDIR, "error-registration-"));
const entry = path.join(dir, "main.mjs");
const base = "https://fixture.invalid/assets/";
const slot = "buildIds";

function run(source) {
  writeFileSync(entry, source);
  return spawnSync(process.env.PAGE_STARTUP_RUNNER, ["--probe-registration", base, slot, entry], { encoding: "utf8" });
}
function native(source) {
  const ctx = vm.createContext({});
  vm.runInContext("globalThis.window = globalThis; Error.stackTraceLimit = 1", ctx);
  new vm.Script(source, { filename: base + "main.mjs" }).runInContext(ctx);
  return ctx[slot];
}
const body = (before, after) => `!(function () {
  const host = typeof window !== "undefined" ? window : {};
  ${before}
  const error = new host.Error();
  ${after}
  const key = error.stack;
  host.buildIds = host.buildIds || {};
  host.buildIds[key] = "example";
})();`;

const liveMapValues =
  body("", "") +
  `
const retained = {};
const map = new Map([["first", "original"], ["second", "old"]]);
const values = map.values();
const next = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(values), "next").value;
if (typeof next !== "function" || next !== values.next || values[Symbol.iterator]() !== values) throw 1;
if (values.next().value !== "original") throw 2;
map.set("second", retained);
map.set("third", "appended");
const second = values.next();
const third = values.next();
if (second.done || second.value !== retained || third.done || third.value !== "appended") throw 3;
const last = values.next();
if (!last.done || last.value !== undefined) throw 4;
map.set("late", 9);
if (!values.next().done) throw 5;
(function () {
  let sequence = "";
  for (const value of new Map([[1, "a"], [2, "b"]]).values()) sequence += value;
  if (sequence !== "ab") throw 6;
  const lookalike = { next };
  let badReceiver = false;
  try { lookalike.next(); } catch { badReceiver = true; }
  if (!badReceiver) throw 7;
})();
`;
native(liveMapValues);
const iterated = run(liveMapValues);
assert.equal(iterated.status, 0, iterated.stderr);
assert.equal(JSON.parse(iterated.stdout).ending, "normal", iterated.stdout);

const entriesSource =
  body("", "") +
  `
(function () {
  const retained = {};
  const object = { [Symbol.iterator]: 0, get first() { delete this.removed; return retained; }, removed: 1 };
  object[2] = 2;
  if (!object.hasOwnProperty("first") || !object.hasOwnProperty("removed") || object.hasOwnProperty("hasOwnProperty")) throw 1;
  const entries = Object.entries(object);
  if (entries.length !== 2 || entries[0][0] !== "2" || entries[0][1] !== 2) throw 2;
  if (entries[1][0] !== "first" || entries[1][1] !== retained || object.hasOwnProperty("removed")) throw 3;
})();
`;
native(entriesSource);
const entries = run(entriesSource);
assert.equal(entries.status, 0, entries.stderr);
assert.equal(JSON.parse(entries.stdout).ending, "normal", entries.stdout);

const proxyEntriesSource = body("", "") + `Object.entries(new Proxy({ a: 1 }, { ownKeys() { return ["a"]; } }));`;
native(proxyEntriesSource);
const proxyEntries = run(proxyEntriesSource);
assert.equal(proxyEntries.status, 0, proxyEntries.stderr);
assert.equal(JSON.parse(proxyEntries.stdout).ending, "unsupported Proxy internal method");

const sliced =
  body("", "") +
  `
const retained = {};
const source = [0, 1, retained, 3];
delete source[1];
const full = source.slice();
const middle = Array.prototype.slice.call(source, -3.8, -1);
const none = source.slice(Infinity);
const clamped = source.slice(-Infinity, 1.9);
if (full === source || full.length !== 4 || 1 in full || full[2] !== retained) throw 1;
if (middle.length !== 2 || 0 in middle || middle[1] !== retained) throw 2;
if (none.length !== 0 || clamped.length !== 1 || clamped[0] !== 0 || source.slice(NaN, 2).length !== 2) throw 3;
const reads = [];
const inherited = { constructor: undefined, get 1() { reads.push(1); return retained; } };
const withInherited = [0, , 2];
Object.setPrototypeOf(withInherited, inherited);
const result = Array.prototype.slice.call(withInherited, 1);
if (reads.length !== 1 || reads[0] !== 1 || result[0] !== retained || result[1] !== 2) throw 4;
`;
native(sliced);
const slice = run(sliced);
assert.equal(slice.status, 0, slice.stderr);
assert.equal(JSON.parse(slice.stdout).ending, "normal", slice.stdout);

const customSpecies = run(body("", "") + "const source = [1]; source.constructor = {}; source.slice();");
assert.equal(customSpecies.status, 0, customSpecies.stderr);
assert.equal(JSON.parse(customSpecies.stdout).ending, "unsupported Array.slice receiver or species");

const decimalPattern =
  body("", "") +
  String.raw`
const digits = new RegExp("^-?(0*)\\d{2,4}$");
if (!digits.test("-00001234") || !digits.test("00") || !digits.test("000000") ||
    digits.test("0") || digits.test("12345") || digits.test("+12") || digits.test("12\n") ||
    digits.test("１２")) throw 1;
`;
native(decimalPattern);
const decimal = run(decimalPattern);
assert.equal(decimal.status, 0, decimal.stderr);
assert.equal(JSON.parse(decimal.stdout).ending, "normal", decimal.stdout);

const numberConstants =
  body("", "") +
  `
if (Number.EPSILON !== 2.220446049250313e-16 ||
    Number.MAX_SAFE_INTEGER !== 9007199254740991 || Number.MIN_SAFE_INTEGER !== -9007199254740991 ||
    Number.MAX_VALUE !== 1.7976931348623157e308 || Number.MIN_VALUE !== 5e-324 ||
    Number.NaN === Number.NaN || Number.POSITIVE_INFINITY !== Infinity ||
    Number.NEGATIVE_INFINITY !== -Infinity) throw 1;
`;
native(numberConstants);
const constants = run(numberConstants);
assert.equal(constants.status, 0, constants.stderr);
assert.equal(JSON.parse(constants.stdout).ending, "normal", constants.stdout);

const stringMatch =
  body("", "") +
  String.raw`
const hook = { [Symbol.match](value) { return value === "text" && this === hook; } };
if ("text".match(hook) !== true) throw 1;
const input = "🚲;key=sample;tail=other";
const capture = input.match(/key=([^;]+)/);
if (capture.length !== 2 || capture[0] !== "key=sample" || capture[1] !== "sample" ||
    capture.index !== 3 || capture.input !== input || capture.groups !== undefined) throw 2;
if ("missing".match(/key=([^;]+)/) !== null) throw 3;
if ("🚲/".match(/\s|\//).index !== 2 || "🚲 ".match(/\s|\//)[0] !== " ") throw 4;
`;
native(stringMatch);
const matched = run(stringMatch);
assert.equal(matched.status, 0, matched.stderr);
assert.equal(JSON.parse(matched.stdout).ending, "normal", matched.stdout);

const substringSource =
  body("", "") +
  `
const text = "a\u{1f600}z";
if (text.substring(3, 1) !== "\u{1f600}") throw 1;
if (text.substring(1, 2).charCodeAt(0) !== 0xd83d) throw 2;
if (text.substring(2, Infinity).charCodeAt(0) !== 0xde00) throw 3;
`;
native(substringSource);
const substring = run(substringSource);
assert.equal(substring.status, 0, substring.stderr);
assert.equal(JSON.parse(substring.stdout).ending, "normal", substring.stdout);

for (const padding of ["", "\n\n// 🚲\n"]) {
  const source = padding + body("", "");
  const [[stack, debugId]] = Object.entries(native(source));
  const result = run(source);
  assert.equal(result.status, 0, result.stderr);
  const report = JSON.parse(result.stdout);
  assert.deepEqual(report.registration, { stack, debugId });
  assert.equal(report.completedSourceUnits, 1);
  assert.equal(report.ending, "normal");
}

const arraySequence =
  body("", "") +
  `
const retained = {};
const values = [1, retained, 3, 4];
if (values.reverse() !== values || values[0] !== 4 || values[1] !== 3 || values[2] !== retained || values[3] !== 1) throw 1;
const words = ["a", , null, true, 9];
if (words.join("|") !== "a|||true|9" || words.join() !== "a,,,true,9" || [].join("+") !== "") throw 2;
const reads = [];
const indexed = [1, 2];
Object.defineProperty(indexed, "0", { get() { reads.push("first"); return "a"; } });
Object.defineProperty(indexed, "1", { get() { reads.push("second"); return "b"; } });
if (indexed.join("") !== "ab" || reads[0] !== "first" || reads[1] !== "second") throw 3;

let trace = "";
const count = {
  valueOf() { trace += "v"; borrowed[0] = "changed"; return this; },
  toString() { trace += "s"; return "2.9"; }
};
const borrowed = {
  0: "a", 1: "b", 2: "tail", read: [].join, flip: [].reverse,
  get length() { trace += "l"; return count; },
  join() { return "own"; }
};
if (borrowed.join() !== "own" || borrowed.read("|") !== "changed|b" || trace !== "lvs") throw 4;
borrowed[0] = "reset";
if (borrowed.flip() !== borrowed || borrowed[0] !== "b" || borrowed[1] !== "changed" ||
    borrowed[2] !== "tail" || trace !== "lvslvs") throw 5;
const empty = { 0: "ignored", read: [].join, flip: [].reverse };
if (empty.read() !== "" || empty.flip() !== empty) throw 6;
empty.length = -1;
if (empty.read() !== "" || empty.flip() !== empty) throw 7;
`;
native(arraySequence);
const sequenced = run(arraySequence);
assert.equal(sequenced.status, 0, sequenced.stderr);
assert.equal(JSON.parse(sequenced.stdout).ending, "normal", sequenced.stdout);

for (const method of ["join", "reverse"]) {
  const abrupt =
    body("", "") +
    `
const marker = {};
let trace = "";
const count = {
  [Symbol.toPrimitive](hint) { trace += hint; throw marker; },
  valueOf() { throw 1; }
};
const target = {
  run: [].${method},
  get length() { trace += "length:"; return count; },
  get 0() { throw 2; }
};
let caught;
try { target.run(); } catch (error) { caught = error; }
if (caught !== marker || trace !== "length:number") throw 3;
const invalid = { run: target.run, length: 1n };
try { invalid.run(); } catch (error) { caught = error; }
if (!(caught instanceof TypeError)) throw 4;
`;
  native(abrupt);
  const result = run(abrupt);
  assert.equal(result.status, 0, result.stderr);
  assert.equal(JSON.parse(result.stdout).ending, "normal", result.stdout);

  // Only the model has a traversal cap. Check it after conversion and before any indexed read.
  const capped = run(
    body("", "") +
      `
const target = { run: [].${method}, length: { valueOf() { return "4294967296"; } }, get 0() { throw 1; } };
target.run();
`
  );
  assert.equal(capped.status, 0, capped.stderr);
  assert.equal(JSON.parse(capped.stdout).ending, "unsupported array length", capped.stdout);
}

const sparseReverse = run(body("", "") + "const values = [1, , , 4]; values.reverse();");
assert.equal(sparseReverse.status, 0, sparseReverse.stderr);
assert.equal(JSON.parse(sparseReverse.stdout).ending, "Array.reverse requires present paired indices");

const featureChecks =
  body("", "") +
  `
if (typeof atob !== "function" || typeof btoa !== "function" || typeof WebSocket !== "function") throw 1;
if (!window.atob || !window.btoa || !window.WebSocket) throw 2;
if (window.atob !== atob || window.btoa !== btoa || window.WebSocket !== WebSocket) throw 3;
`;
const features = run(featureChecks);
assert.equal(features.status, 0, features.stderr);
assert.equal(JSON.parse(features.stdout).ending, "normal", features.stdout);
// The page's feature guard selects the registry; a symbol key and its spelling
// address separate properties. Exercise both the global and the read binding.
const symbols =
  body("", "") +
  `
(function () {
  const factory = Symbol;
  const key = typeof Symbol === "function" && typeof Symbol.for === "function" ? Symbol.for("label") : null;
  if (typeof factory !== "function" || typeof key !== "symbol") throw 1;
  const again = factory.for("la" + "bel");
  if (key !== again || key === factory.for("other")) throw 2;
  const table = { label: 1 };
  table[key] = 2;
  if (table[again] !== 2 || table.label !== 1) throw 3;
})();
`;
native(symbols);
const registry = run(symbols);
assert.equal(registry.status, 0, registry.stderr);
assert.equal(JSON.parse(registry.stdout).ending, "normal", registry.stdout);

const reflectionSource =
  body("", "") +
  `
(function () {
  const fresh = Symbol("fresh");
  const registered = Symbol.for("registered");
  const obj = Object.create({ inherited: true });
  obj[fresh] = true;
  obj.second = 2;
  obj[10] = 10;
  obj[2] = 0;
  obj[registered] = 3;
  Object.defineProperty(obj, "hidden", { get() { throw "getter ran"; } });
  obj[Symbol.iterator] = 1;
  const all = Reflect.ownKeys(obj);
  const names = Object.getOwnPropertyNames(obj);
  const symbols = Object.getOwnPropertySymbols(obj);
  if (all.length !== 7 || names.length !== 4 || symbols.length !== 3) throw 1;
  if (names[0] !== "2" || names[1] !== "10" || names[2] !== "second" || names[3] !== "hidden") throw 2;
  if (symbols[0] !== fresh || symbols[1] !== registered || symbols[2] !== Symbol.iterator) throw 3;
  for (let i = 0; i < 4; i++) if (all[i] !== names[i]) throw 4;
  for (let i = 0; i < 3; i++) if (all[i + 4] !== symbols[i]) throw 5;
  if (!Array.isArray(all) || all === Reflect.ownKeys(obj)) throw 6;
  const boxed = Object.getOwnPropertyNames("😀");
  if (boxed.length !== 3 || boxed[0] !== "0" || boxed[1] !== "1" || boxed[2] !== "length") throw 7;
  let refused = false;
  try { Reflect.ownKeys("text"); } catch { refused = true; }
  if (!refused) throw 8;
})();
`;
native(reflectionSource);
const reflection = run(reflectionSource);
assert.equal(reflection.status, 0, reflection.stderr);
assert.equal(JSON.parse(reflection.stdout).ending, "normal", reflection.stdout);

// A feature check inspects the ambient function; a literal has its own type
// even when the ambient binding is shadowed.
const bigint =
  body("", "") +
  `
if (typeof BigInt !== "function" || typeof 1n !== "bigint") throw 1;
(function (BigInt) {
  if (typeof BigInt !== "number" || typeof 0xffn !== "bigint") throw 2;
})(0);
`;
native(bigint);
const bigints = run(bigint);
assert.equal(bigints.status, 0, bigints.stderr);
assert.equal(JSON.parse(bigints.stdout).ending, "normal", bigints.stdout);

const sortTuples =
  body("", "") +
  `
const first = [2, "first"];
const second = [2, "second"];
const third = [-1, "third"];
const tuples = [first, second, third];
if (tuples.sort((a, b) => a[0] - b[0]) !== tuples ||
    tuples[0] !== third || tuples[1] !== first || tuples[2] !== second) throw 1;
`;
native(sortTuples);
const sort = run(sortTuples);
assert.equal(sort.status, 0, sort.stderr);
assert.equal(JSON.parse(sort.stdout).ending, "normal", sort.stdout);

const unsupportedSort = run(body("", "") + "const tuples = [[2], [1]]; tuples.sort((a, b) => a[0] + b[0]);");
assert.equal(unsupportedSort.status, 0, unsupportedSort.stderr);
assert.equal(
  JSON.parse(unsupportedSort.stdout).ending,
  "Array.sort needs a pure numeric tuple comparator or a deployment observation"
);

// Template objects are allocated before real source units, even when their
// tagged literal appears later. They must not supply the capture location.
const tagged = body("", "") + "\nfunction tag(parts) { return parts[0]; }\nconst label = tag`later`;";
const withSetup = run(tagged);
assert.equal(withSetup.status, 0, withSetup.stderr);
const setupReport = JSON.parse(withSetup.stdout);
assert.equal(setupReport.syntheticSetupUnits, 1);
assert.equal(setupReport.completedSourceUnits, 3);
assert.deepEqual(Object.entries(native(tagged)), [[setupReport.registration.stack, setupReport.registration.debugId]]);
// A normal JS return alone is insufficient: a replaced stack no longer
// registers the physical constructor frame. Actual setter and data override.
for (const after of ['error.stack = "custom";', 'delete error.stack; error.stack = "custom";']) {
  const source = body("", after);
  assert.deepEqual(Object.keys(native(source)), ["custom"]);
  const result = run(source);
  assert.notEqual(result.status, 0);
  assert.match(result.stderr, /registry key differs/);
}
const replaced = body("", "")
  .replace("new host.Error()", "new obj.Error()")
  .replace("const error", "const obj = {Error: null}; const error");
assert.throws(() => native(replaced), /not a constructor/);
assert.notEqual(run(replaced).status, 0);
const ambiguous = run(body("", "new host.Error();"));
assert.notEqual(ambiguous.status, 0);
assert.match(ambiguous.stderr, /expected one constructor site/);
// A constructor in another function has a different frame, even when it
// ultimately returns an intrinsic Error and the identifier is named Error.
const indirect =
  body("", "").replace("new host.Error()", "new Error()") + "\nfunction Error() { return new window.Error(); }";
const otherFrame = run(indirect);
assert.notEqual(otherFrame.status, 0);
assert.match(otherFrame.stderr, /expected a supported anonymous IIFE/);
// Verify module hoisting and every lookup-table write in V8 and CoreJS.
// UTF-16 indexing must keep the two halves of an astral character distinct.
const alphabet = "b🚲a";
const source =
  body("", "") +
  `
if (i !== undefined || end !== undefined) throw 1;
const letters = ${JSON.stringify(alphabet)}, forward = [], reverse = [];
for (var i = 0, end = letters.length; i < end; ++i)
  (forward[i] = letters[i], reverse[letters.charCodeAt(i)] = i);
if (i !== end || end !== ${alphabet.length}) throw 2;
${Array.from(
  { length: alphabet.length },
  (_, i) =>
    `if (forward[${i}] !== ${JSON.stringify(alphabet[i])} || reverse[${alphabet.charCodeAt(i)}] !== ${i}) throw 3;`
).join("\n")}
`;
native(source);
const loop = run(source);
assert.equal(loop.status, 0, loop.stderr);
assert.equal(JSON.parse(loop.stdout).ending, "normal", loop.stdout);

const views =
  body("", "") +
  `
const view = new Uint8Array(1);
const alias = new Uint8Array(view.buffer);
const methods = {
  read() { return this[0]; },
  get original() { return this; },
  1: 99,
  "-0": 99,
};
Object.setPrototypeOf(methods, Uint8Array.prototype);
if (Object.setPrototypeOf(view, methods) !== view) throw 4;
if (Object.getPrototypeOf(view) !== methods || view.original !== view) throw 5;
if (!(view instanceof Uint8Array)) throw 6;
view[0] = 298;
if (view.read() !== 42 || alias[0] !== 42 || view.length !== 1) throw 7;
if (view[1] !== undefined || view["-0"] !== undefined || (1 in view) || !("0" in view)) throw 8;
if (alias.read !== undefined || Object.getOwnPropertyDescriptor(view, "0").value !== 42) throw 9;
Object.setPrototypeOf(view, null);
if (view instanceof Uint8Array || view.read !== undefined || view[0] !== 42) throw 10;
`;
native(views);
const typedArrays = run(views);
assert.equal(typedArrays.status, 0, typedArrays.stderr);
assert.equal(JSON.parse(typedArrays.stdout).ending, "normal", typedArrays.stdout);

// NativeError heritage reads the current binding and follows the live heap
// prototype. A local binding with the same name can supply a different base.
const errors =
  body("", "") +
  `
const saved = RangeError;
function derive(base) { return class extends base {}; }
const Derived = derive(saved);
if (typeof RangeError !== "function" || typeof TypeError !== "function") throw 1;
if (RangeError !== window.RangeError || TypeError !== window.TypeError || RangeError === TypeError) throw 2;
if (Object.getPrototypeOf(saved) !== Error || Object.getPrototypeOf(saved.prototype) !== Error.prototype) throw 3;
if (Object.getPrototypeOf(Derived) !== saved || Object.getPrototypeOf(Derived.prototype) !== saved.prototype) throw 4;
if (saved.prototype.constructor !== saved || saved.name !== "RangeError" || saved.length !== 1) throw 5;
saved.prototype.message = "changed";
if (Derived.prototype.message !== "changed" || TypeError.prototype.message !== "") throw 6;
(function (RangeError) {
  const Other = derive(RangeError);
  if (Object.getPrototypeOf(Other) !== TypeError || Other.prototype.name !== "TypeError") throw 7;
})(TypeError);
`;
native(errors);
const heritage = run(errors);
assert.equal(heritage.status, 0, heritage.stderr);
assert.equal(JSON.parse(heritage.stdout).ending, "normal", heritage.stdout);
