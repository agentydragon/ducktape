import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { writeFileSync } from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { assertCoreJSResult } from "./test262_conformance.mjs";

function parse(source) {
  const file = path.join(process.env.TEST_TMPDIR, "input.js");
  writeFileSync(file, source);
  return JSON.parse(execFileSync(process.env.TEST262_NATIVE_JS, ["parse", file], { encoding: "utf8" }));
}

function run(mode, program) {
  const file = path.join(process.env.TEST_TMPDIR, "program.jsonl");
  writeFileSync(file, JSON.stringify(program) + "\n");
  return JSON.parse(execFileSync(process.env.TEST262_COREJS, [mode, file], { encoding: "utf8" }));
}

// A recording can make this incorrect assertion pass, but the ECMAScript world computes 65.
const program = parse('if ("A".codePointAt() !== 0) throw "wrong code point";');
const recorded = {
  ...program,
  world: [{ fn: "String.prototype.codePointAt", this: ["s", "A"], args: [], ret: ["d", "0000000000000000"] }],
};
const replay = run("--ast", recorded);
assert.equal(replay.end, "normal", JSON.stringify(replay));
assert.equal(replay.world, "");
assert.equal(replay.left, 0);
const independent = run("--ast-ecmascript", program);
assert.equal(independent.end, "throw");
assert.equal(independent.detail, "string:wrong code point");
const mixed = run("--ast-ecmascript", recorded);
assert.equal(mixed.end, "malformed");
assert.match(mixed.detail, /recording/);

// Missing deployment inputs must stop the run even inside a catch clause.
const unsupported = run("--ast-ecmascript", parse("try { Math.random(); } catch (e) {}"));
assert.equal(unsupported.end, "unknown");
assert.match(unsupported.detail, /Math\.random/);

// Both properties name the same callable. A saved read stays valid, but a
// fresh one cannot rely on the initial Function.prototype.call descriptor.
const valuesCall = `
  "use strict";
  const f = Array.prototype.values;
  const alias = Array.prototype[Symbol.iterator];
  const saved = f.call;
  if (alias.call !== saved || saved !== Function.prototype.call) throw "initial";
`;
const restored =
  valuesCall +
  `
  Function.prototype.call = 1;
  Function.prototype.call = saved;
  if (alias.call !== saved) throw "restored";
`;
vm.runInNewContext(restored);
assertCoreJSResult("restored inherited call", run("--ast-ecmascript", parse(restored)));

for (const body of [
  'Function.prototype.call = 1; if (f.call === 1) throw "live";',
  'delete Function.prototype.call; if (alias.call === undefined) throw "live";',
  'Object.defineProperty(Function.prototype, "call", { get() { throw "live"; } }); alias.call;',
]) {
  const script = valuesCall + body;
  assert.throws(
    () => vm.runInNewContext(script),
    (e) => e === "live"
  );
  const result = run("--ast-ecmascript", parse(script));
  assert.equal(result.end, "unknown", JSON.stringify(result));
  assert.match(result.detail, /cannot verify %Array\.prototype\.values%\.call/);
}

function checkStrict(label, source) {
  const script = `"use strict";\n${source}`;
  vm.runInNewContext(script, {}, { filename: label });
  assertCoreJSResult(label, run("--ast-ecmascript", parse(script)));
}

checkStrict(
  "stateful test advances on a hit and resets on a miss",
  `
  const global = /a+/g;
  global.lastIndex = 1.5;
  if (!global.test("bbaa") || global.lastIndex !== 4) throw "global hit";
  if (global.test("bbaa") || global.lastIndex !== 0) throw "global miss";
  const sticky = /a+/gy;
  if (sticky.test("baa") || sticky.lastIndex !== 0) throw "sticky skipped";
  sticky.lastIndex = 1;
  if (!sticky.test("baa") || sticky.lastIndex !== 3) throw "sticky hit";
  `
);

checkStrict(
  "test reads exec once before lastIndex and propagates getter failures",
  `
  const r = /a+/y;
  const exec = r.exec;
  const reason = {};
  let reads = 0;
  Object.defineProperty(r, "exec", { get() {
    if (++reads === 2) throw reason;
    this.lastIndex = 1;
    return exec;
  }});
  if (!r.test("baa") || reads !== 1 || r.lastIndex !== 3) throw "read order";
  let caught = false;
  try { r.test("baa"); } catch (e) { caught = e === reason; }
  if (!caught || r.lastIndex !== 3) throw "getter failure";
  `
);

// Even a reset from zero to zero must write lastIndex.
const readOnlyIndex = `
  "use strict";
  const r = /a+/g;
  Object.defineProperty(r, "lastIndex", { writable: false });
  r.test("b");
`;
assert.throws(() => vm.runInNewContext(readOnlyIndex), { name: "TypeError" });
const reset = run("--ast-ecmascript", parse(readOnlyIndex));
assert.equal(reset.end, "throw");
assert.equal(reset.detail, "TypeError");

const replaced = run("--ast-ecmascript", parse('const r = /a+/g; r.exec = () => null; r.test("a");'));
assert.equal(replaced.end, "unknown");
assert.match(replaced.detail, /replaced exec/);

// A throw uses the intrinsic prototype even under a shadowing binding.
// Two failures allocate distinct objects, but a rethrow keeps the same one.
checkStrict(
  "descriptor error identity",
  `
  function reject(TypeError) {
    try { Object.defineProperty({}, "x", { get: 0 }); }
    catch (e) { return e; }
    throw "missing rejection";
  }
  const first = reject(null);
  const second = reject(null);
  if (first === second || first.constructor !== TypeError) throw "wrong identity";
  if (Object.getPrototypeOf(first) !== TypeError.prototype) throw "wrong prototype";
  TypeError.prototype.mark = 1;
  first.mark = 2;
  try { throw first; }
  catch (again) {
    if (again !== first || again.mark !== 2 || second.mark !== 1) throw "wrong alias";
  }
`
);

checkStrict(
  "descriptor rejection order",
  `
  const target = {};
  const sentinel = {};
  let reads = "";
  let failure;
  try {
    Object.defineProperties(target, {
      first: { value: 1 },
      bad: {
        get get() { reads += "g"; return 0; },
        get set() { reads += "s"; throw sentinel; }
      }
    });
  } catch (e) { failure = e; }
  if (reads !== "g" || failure.constructor !== TypeError) throw "late rejection";
  if (target.hasOwnProperty("first")) throw "early write";
  try {
    Object.defineProperty(target, "x", {
      value: 1, get: undefined,
      get set() { reads += "s"; throw sentinel; }
    });
  } catch (e) { failure = e; }
  if (reads !== "gs" || failure !== sentinel) throw "masked getter throw";
`
);

// Neither an engine-specific message nor a stack trace follows from the realm.
for (const key of ["message", "stack"]) {
  const result = run(
    "--ast-ecmascript",
    parse(`
    try { Object.defineProperty({}, "x", { set: false }); }
    catch (e) { try { e.${key}; } catch (ignored) {} }
  `)
  );
  assert.equal(result.end, "unknown", JSON.stringify(result));
  assert.match(result.detail, /unobserved own property/);
}

// A valid descriptor can still be refused. Reusing the caught TypeError
// as a getter fails during conversion and must produce a different object.
checkStrict(
  "refused update and non-callable getter",
  `
  const target = {};
  Object.defineProperty(target, "x", { value: 1 });
  const update = { value: 2 };
  if (Reflect.defineProperty(target, "x", update) !== false) throw "expected refusal";
  let first;
  let second;
  try { Object.defineProperty(target, "x", update); } catch (e) { first = e; }
  if (!first || first.constructor !== TypeError) throw "missing update rejection";
  try { Object.defineProperty(target, "y", { get: first }); } catch (e) { second = e; }
  if (!second || second.constructor !== TypeError || first === second) throw "wrong getter rejection";
  if (target.x !== 1 || target.hasOwnProperty("y")) throw "unexpected write";
`
);

// Non-extensibility blocks additions. Existing elements still accept direct
// writes, and an invalid numeric index has its own rejection rules.
checkStrict(
  "non-extensible integer view",
  `
  const view = new Uint8Array(1);
  Reflect.preventExtensions(view);
  view[0] = 7;
  if (view[0] !== 7) throw "lost element write";
  if (Reflect.set(view, "extra", 8) || Reflect.defineProperty(view, "01", {value: 8}))
    throw "added ordinary property";
  if (Reflect.defineProperty(view, "1", {value: 8}) || Reflect.defineProperty(view, "-0", {}))
    throw "defined invalid index";
  if (!Reflect.set(view, "1", 8) || view[1] !== undefined) throw "invalid index set";
  const sentinel = {};
  let caught;
  try { Reflect.defineProperty(view, "0", { get value() { throw sentinel; } }); }
  catch (error) { caught = error; }
  if (caught !== sentinel || view[0] !== 7) throw "lost descriptor getter throw";
`
);

// Node can define an existing element. CoreJS stops before assuming either
// success or refusal, even when descriptor conversion changed extensibility.
function checkElementDefinition(source) {
  const script = `"use strict";
    const view = new Uint8Array(1);
    const alias = view;
    const define = Reflect.defineProperty;
    ${source}`;
  vm.runInNewContext(script);
  const result = run("--ast-ecmascript", parse(script));
  assert.equal(result.end, "unknown", JSON.stringify(result));
  assert.equal(result.detail, "unsupported array or typed-array property definition");
}

checkElementDefinition('if (!define(view, "0", {value: 7}) || view[0] !== 7) throw "element refused";');
for (const write of [
  'define(alias, "0", {value: 7})',
  'Object.defineProperty(alias, "0", {value: 7}) === view',
  'Reflect.set(alias, "0", 7)',
  'Reflect.set({}, "0", 7, alias)',
]) {
  checkElementDefinition(`
    Reflect.preventExtensions(view);
    if (!(${write}) || view[0] !== 7) throw "existing element refused";
  `);
}
checkElementDefinition(`
  const desc = { get value() { Reflect.preventExtensions(alias); return 7; } };
  if (!define(view, "0", desc) || view[0] !== 7 || Reflect.isExtensible(view))
    throw "missed descriptor mutation";
`);
checkElementDefinition(`
  Reflect.preventExtensions(alias);
  const sentinel = {};
  const value = { valueOf() { throw sentinel; } };
  let caught;
  try { define(view, "0", { value }); } catch (error) { caught = error; }
  if (caught !== sentinel || view[0] !== 0) throw "swallowed conversion error";
`);
