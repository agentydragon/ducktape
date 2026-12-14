import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

function check(body, { refusal, expected = {}, promise = "ecmascript" } = {}) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "object-identity-"));
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "moves.json");
  const out = path.join(root, "out");
  writeFileSync(entry, "const convert = Object;\n" + body);
  writeFileSync(log, JSON.stringify([{ source: "entry.mjs", target: "convert.mjs", units: [0] }]));
  const native = observeModule(entry);
  assert.deepEqual(native, { output: "", exports: expected });
  const run = spawnSync(process.env.OPERATIONS, ["--host-promise", promise, entry, log, out], {
    encoding: "utf8",
  });
  assert.ifError(run.error);
  assert.equal(run.status, refusal ? 1 : 0, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(existsSync(out), !refusal);
  if (refusal) {
    assert.equal(verdict.reference.end, "stopped", body);
    assert.equal(verdict.reference.reason, refusal, body);
    assert.equal(verdict.certificateStartup, undefined);
  } else {
    assert.equal(verdict.mode, "certified-startup");
    assert.equal(verdict.reference.end, "normal");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), native);
  }
}

test("Object returns its first callable argument without invoking or coercing it", () => {
  check(`
    const receiver = { convert };
    let effects = 0;
    function first() { throw 1; }
    function second() { throw 1; }
    first.valueOf = first;
    first.toString = second;
    if (receiver.convert(first, ++effects) !== first || effects !== 1) throw 2;
    if (convert(second) === first || convert(first).toString !== second) throw 3;
    if (convert(WeakMap) !== WeakMap || convert(Map) === WeakMap) throw 4;
    if (receiver.convert(Object) !== Object || convert(Array) !== Array) throw 5;
  `);
});

test("Object preserves the original heap alias without reading conversion hooks", () => {
  check(
    `
    const value = { count: 1 };
    let reads = 0;
    function fail() { reads++; throw 1; }
    Object.defineProperties(value, {
      valueOf: { get: fail },
      toString: { get: fail },
      extra: { get: fail },
    });
    const alias = convert(value);
    if (alias !== value || reads !== 0) throw 2;
    alias.count++;
    if (value.count !== 2) throw 3;
    value.count = 7;
    if (alias.count !== 7) throw 4;
    export const result = [alias === value, alias.count, reads];
  `,
    { expected: { result: [true, 7, 0] } }
  );
});

test("preventing extensions through the alias affects only the original object", () => {
  check(
    `
    const original = Object.create(null);
    const other = {};
    const alias = convert(original);
    if (Object.preventExtensions(alias) !== original) throw 1;
    if (Object.isExtensible(original) || !Object.isExtensible(other)) throw 2;
    export const flags = [Object.isExtensible(alias), Object.isExtensible(other)];
  `,
    { expected: { flags: [false, true] } }
  );
});

test("later arguments run before conversion and can replace both a binding and a method", () => {
  check(
    `
    const original = { count: 1 };
    let value = original;
    const receiver = { convert };
    function replace() {
      value.count++;
      value = { count: 3 };
      receiver.convert = function Object(arg) { return this === receiver && arg === original ? value : null; };
      return value;
    }
    const saved = receiver.convert(value, replace());
    if (saved !== original || saved.count !== 2 || receiver.convert(original) !== value) throw 1;
    let caught = 0;
    function stop() { throw 7; }
    try { convert(value, stop()); } catch (error) { caught = error; }
    if (caught !== 7) throw 2;
    export const result = [saved.count, value.count, caught];
  `,
    { expected: { result: [2, 3, 7] } }
  );
});

test("a strict arguments object keeps its unmapped indices without reading callee", () => {
  check(`
    function update(first) {
      const alias = convert(arguments);
      if (alias !== arguments) throw 1;
      alias[0] = 7;
      if (arguments[0] !== 7 || first !== 3) throw 2;
    }
    update(3);
  `);
});

test("arguments.toString reads the live tag once on the original object", () => {
  check(
    `
    function capture() { return arguments; }
    const original = capture(1);
    const alias = convert(original);
    const key = Symbol.toStringTag;
    let reads = 0;
    const parent = {
      get [key]() {
        if (this !== original) throw 1;
        reads++;
        this[0]++;
        Object.defineProperty(this, key, { value: "own", configurable: true });
        return "inherited";
      }
    };
    Object.setPrototypeOf(alias, parent);
    const first = alias.toString();
    const second = original.toString();
    if (first !== "[object inherited]" || second !== "[object own]" || reads !== 1 || alias[0] !== 2) throw 2;
    delete original[key];
    const third = original.toString();
    if (third !== first || alias[0] !== 3 || reads !== 2) throw 3;
    export const result = [first, second, third, original[0], reads];
  `,
    { expected: { result: ["[object inherited]", "[object own]", "[object inherited]", 3, 2] } }
  );
});

test("the arguments brand survives property changes and non-string tags are never coerced", () => {
  check(
    `
    function capture() { return arguments; }
    const alias = convert(capture(1));
    delete alias[0];
    delete alias.length;
    delete alias[Symbol.iterator];
    const key = Symbol.toStringTag;
    const other = { toString() { throw 1; }, valueOf() { throw 2; } };
    const first = alias.toString(alias[key] = other);
    const second = alias.toString(alias[key] = "");
    if (first !== "[object Arguments]" || second !== "[object ]") throw 3;
    export const result = [first, second];
  `,
    { expected: { result: ["[object Arguments]", "[object ]"] } }
  );
});

test("a throwing tag getter preserves its writes and exact exception", () => {
  check(
    `
    function capture() { return arguments; }
    const original = capture();
    const alias = convert(original);
    const marker = {};
    let caught;
    let reads = 0;
    Object.defineProperty(alias, Symbol.toStringTag, { get() {
      reads++;
      this.seen = marker;
      throw marker;
    } });
    try { original.toString(); } catch (error) { caught = error; }
    if (caught !== marker || alias.seen !== marker || reads !== 1) throw 1;
    export { reads };
  `,
    { expected: { reads: 1 } }
  );
});

test("an opaque tag result still requires a known type", () => {
  check(
    `
    function capture() { return arguments; }
    const alias = convert(capture());
    alias[Symbol.toStringTag] = Object.getOwnPropertyDescriptor;
    export const result = alias.toString();
  `,
    {
      expected: { result: "[object Arguments]" },
      refusal: "host value %Object.getOwnPropertyDescriptor% is inspected",
    }
  );
});

test("a saved defineProperty works directly and through Object", () => {
  const use = `
    const target = {};
    if (define(target, "key", { value: 7 }) !== target || target.key !== 7) throw 1;
  `;
  check(`const define = convert.defineProperty;${use}`);
  check("if (convert(Object.defineProperties) !== Object.defineProperties) throw 1;");
  check(`const define = convert(convert.defineProperty);${use}`);
});

test("Object keeps the resolved defineProperty even if a later argument replaces the alias", () => {
  check(
    `
    let method = convert.defineProperty;
    let calls = 0;
    function replace() {
      method = function defineProperty() { calls++; return 23; };
      return method;
    }
    const saved = convert(method, replace());
    const current = convert(method);
    if (typeof saved !== "function" || saved !== Object.defineProperty) throw 1;
    if (saved === Object.defineProperties || current === saved || current !== method || calls !== 0) throw 2;
    const target = {};
    if (saved(target, "key", { value: 7 }) !== target || target.key !== 7) throw 3;
    const value = current();
    if (value !== 23 || calls !== 1) throw 4;
    export const result = [typeof saved, saved === Object.defineProperty, target.key, value, calls];
  `,
    { expected: { result: ["function", true, 7, 23, 1] } }
  );
});

test("the intrinsic identity supplies no property read, host write or other method conversion", () => {
  check('if (typeof convert.defineProperty !== "function") throw 1;', {
    promise: "native-object-freeze",
    refusal: "unsupported host reference %Object%.defineProperty",
  });
  check(
    `
    const original = convert.defineProperty;
    convert.defineProperty = function defineProperty() { return 23; };
    const changed = convert(Object.defineProperty);
    convert.defineProperty = original;
    if (changed === original || changed() !== 23) throw 1;
  `,
    { refusal: "an object is written to a property of host value %Object%" }
  );
  check(
    `
    const other = convert.getOwnPropertyDescriptor;
    if (typeof other !== "function" || convert(other) !== other) throw 1;
  `,
    { refusal: "unimplemented host function %Object%" }
  );
});

test("converting defineProperty preserves identity without answering symbol presence or reads", () => {
  const refusal = "a symbol property of host value %Object.defineProperty%";
  const builtin = "const fn = convert(convert.defineProperty);";
  check(`${builtin} export const present = Symbol.toStringTag in fn;`, { refusal, expected: { present: false } });

  for (const [expression, value, count] of [
    ["key in fn", true, 0],
    ["fn[key]", "seen", 1],
  ]) {
    const probe = `
      const key = Symbol.toStringTag;
      let reads = 0;
      Object.defineProperties(Function.prototype, {
        [key]: { configurable: true, get() { reads++; return this === fn ? "seen" : "wrong"; } }
      });
      export const result = ${expression};
      delete Function.prototype[key];
      if (result !== ${JSON.stringify(value)} || reads !== ${count}) throw 1;
      export { reads };
    `;
    const expected = { result: value, reads: count };
    check(`const fn = convert(function defineProperty() {});${probe}`, { expected });
    check(builtin + probe, { refusal, expected });
  }
});

test("boxing, allocation and other host objects stay on the host path", () => {
  const call = "unimplemented host function %Object%";
  for (const body of [
    "if (typeof convert() !== 'object') throw 1;",
    "if (typeof convert(null) !== 'object') throw 1;",
    "if (typeof convert(undefined) !== 'object') throw 1;",
    "if (convert(42) === 42) throw 1;",
    "if (convert(false) === false) throw 1;",
    "if (convert('WeakMap') === 'WeakMap') throw 1;",
    "if (convert(Math) !== Math) throw 1;",
  ]) {
    check(body, { refusal: call });
  }
});

test("an exotic heap object, including a proxy, is returned unchanged without traps", () => {
  for (const body of [
    "const array = []; if (convert(array) !== array) throw 1;",
    "const map = new Map(); if (convert(map) !== map) throw 1;",
    "const promise = Promise.resolve(42); if (convert(promise) !== promise) throw 1;",
    "const pattern = /example/; if (convert(pattern) !== pattern) throw 1;",
    "const proxy = new Proxy({}, { get() { throw 1; }, getPrototypeOf() { throw 2; } }); if (convert(proxy) !== proxy) throw 3;",
    "const f = new Proxy(() => 0, { get() { throw 1; } }); if (convert(f) !== f) throw 2;",
  ]) {
    check(body);
  }
});

test("the constructor path keeps the new target even with an ordinary argument", () => {
  const refusal = "unimplemented host constructor %Object%";
  check("if (new convert(WeakMap) !== WeakMap) throw 1;", { refusal });
  check("const value = {}; if (new convert(value) !== value) throw 1;", { refusal });
  check(
    `
    class Base extends convert {}
    class Child extends Base {}
    const value = { count: 1 };
    const result = new Child(value);
    if (result === value || Object.getPrototypeOf(result) !== Child.prototype) throw 1;
    result.count = 2;
    if (value.count !== 1) throw 2;
    export const counts = [value.count, result.count];
  `,
    { expected: { counts: [1, 2] } }
  );
});
