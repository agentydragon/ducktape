import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { runInNewContext } from "node:vm";

function run(source, { flags = [], units = [0], status, batch = false }) {
  const root = mkdtempSync(path.join(process.env.TEST_TMPDIR, "startup-"));
  const entry = path.join(root, "entry.mjs");
  const log = path.join(root, "move.json");
  const out = path.join(root, "out");
  writeFileSync(entry, source);
  const move = { source: "entry.mjs", target: "worker.mjs", units };
  writeFileSync(log, JSON.stringify(batch ? [{ op: "batch", moves: [move] }] : [move]));
  const child = spawnSync(process.env.OPERATIONS, [...flags, entry, log, out], { encoding: "utf8" });
  assert.ifError(child.error);
  assert.equal(child.status, status, child.stdout + child.stderr);
  assert.equal(existsSync(out), status === 0);
  return JSON.parse(child.stdout);
}

const exact = "const x = 42; export { x };";

test("certify normal startup in the reference world", () => {
  const verdict = run(exact, { status: 0 });
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(verdict.certificateStartup, { end: "normal", world: "reference", candidateCertifiedNormal: true });
  assert.equal(verdict.allOutcomesFailure, undefined);
});

test("a derived Error cannot be certified with the intrinsic prototype", () => {
  const flags = ["--host-promise", "ecmascript", "--reference-error-realm", "node"];
  const body = `
    class Alternate extends Error {}
    Alternate.prototype.message = "alternate";
    if (new Alternate().message !== "alternate") throw 1;
  `;
  runInNewContext(body);
  const refused = run(exact + body, { flags, status: 1 });
  assert.equal(refused.reference.end, "stopped");
  assert.equal(refused.reference.reason, "Error construction requires the intrinsic Error new target");
  assert.equal(refused.certificateStartup, undefined);
});

test("Error layout is explicit evidence, including absence, descriptors and inherited reads", () => {
  const host = ["--host-promise", "ecmascript"];
  const presence = `"captureStackTrace" in Error`;
  const missing = run(exact + presence + ";", { flags: host, status: 1 });
  assert.equal(missing.reference.end, "stopped");
  assert.match(missing.reason, /unclassified host in captureStackTrace/);
  assert.equal(missing.certificateStartup, undefined);

  const probes = {
    node: `
      const d = Object.getOwnPropertyDescriptor(Error, "captureStackTrace");
      if (!("captureStackTrace" in Error) || typeof d.value !== "function" ||
          d.value !== Error.captureStackTrace || !d.writable || d.enumerable || !d.configurable) throw 1;
      if (TypeError.captureStackTrace !== d.value || Error.stackTraceLimit !== 10 || "isError" in Error) throw 2;
      delete Error.captureStackTrace;
      if ("captureStackTrace" in TypeError) throw 3;
    `,
    standard: `
      if ("captureStackTrace" in Error || typeof Error.captureStackTrace !== "undefined" ||
          Object.getOwnPropertyDescriptor(Error, "captureStackTrace") !== undefined) throw 4;
      if ("stackTraceLimit" in Error || "captureStackTrace" in RangeError) throw 5;
      Function.prototype.captureStackTrace = 17;
      if (!("captureStackTrace" in Error) || Error.captureStackTrace !== 17) throw 6;
    `,
  };
  for (const [realm, layout] of Object.entries(probes)) {
    const probe =
      layout +
      `
      const inherited = new Error();
      const own = Error("own");
      Error.prototype.message = "changed";
      if (inherited.message !== "changed" || own.message !== "own") throw 7;
    `;
    const flags = [...host, "--reference-error-realm", realm];
    const setup = realm === "standard" ? "delete Error.captureStackTrace; delete Error.stackTraceLimit;" : "";
    const file = path.join(process.env.TEST_TMPDIR, `error-${realm}.mjs`);
    writeFileSync(file, setup + exact + probe);
    const native = spawnSync(process.execPath, [file], { encoding: "utf8" });
    assert.ifError(native.error);
    assert.equal(native.status, 0, native.stderr);
    const verdict = run(exact + probe, { flags, status: 0 });
    assert.equal(verdict.referenceErrorRealm, realm);
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    const mismatch = run(exact + `if ((${presence}) === ${realm === "node"}) throw 7;`, { flags, status: 1 });
    assert.equal(mismatch.reference.end, "threw");
    assert.equal(mismatch.certificateStartup, undefined);
  }
});

test("native descriptor aliases keep symbol keys distinct and read descriptor fields in order", () => {
  const flags = ["--host-promise", "ecmascript"];
  const body = `
    const define = Object.defineProperty;
    const read = Object.getOwnPropertyDescriptor;
    const key = Symbol.hasInstance;
    const target = { "Symbol.hasInstance": 4 };
    let order = "";
    const result = define(target, key, {
      get enumerable() { order += "e"; return true; },
      get configurable() { order += "c"; return true; },
      get value() { order += "v"; return 17; },
      get writable() { order += "w"; return false; }
    });
    if (result !== target || order !== "ecvw") throw 1;
    if (read(target, "Symbol.hasInstance").value !== 4 || target[key] !== 17) throw 2;
    const desc = read(target, key);
    if (!desc.enumerable || !desc.configurable || desc.writable || desc.value !== 17) throw 3;
  `;
  runInNewContext(body);
  const verdict = run(exact + body, { flags, status: 0 });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const opaque = run(exact + "Object.is(Symbol.hasInstance, Symbol.hasInstance);", { flags, status: 1 });
  assert.equal(opaque.reference.end, "stopped");
  assert.equal(opaque.certificateStartup, undefined);
});

test("instanceof distinguishes inherited intrinsic, absent and noncallable methods", () => {
  const flags = ["--host-promise", "ecmascript"];
  const body = `
    function Box() {}
    const item = new Box();
    const key = Symbol.hasInstance;
    if (!(item instanceof Box) || ({} instanceof Box) || (1 instanceof Box)) throw 1;
    const plain = { [key]: Box[key] };
    if (item instanceof plain) throw 2;
    Object.defineProperty(Box, key, { value: undefined });
    if (!(item instanceof Box)) throw 3;
  `;
  runInNewContext(body);
  assert.equal(run(exact + body, { flags, status: 0 }).certificateStartup.candidateCertifiedNormal, true);
  for (const expression of ["1 instanceof {}", "1 instanceof { [Symbol.hasInstance]: 42 }"]) {
    assert.throws(() => runInNewContext(expression), { name: "TypeError" });
    const verdict = run(exact + expression + ";", { flags, status: 1 });
    assert.equal(verdict.reference.end, "stopped", verdict.reason);
    assert.equal(verdict.reference.cause, "engine-error");
  }
});

test("instanceof reads the live inherited method and honors an own override", () => {
  const body = `
    const key = Symbol.hasInstance;
    const proto = { [key]() { return false; } };
    const rhs = Object.create(proto);
    if (2 instanceof rhs) throw 1;
    proto[key] = function (x) { return this === rhs && x === 2; };
    if (!(2 instanceof rhs) || (3 instanceof rhs)) throw 2;
    Object.defineProperty(rhs, key, { value() { return false; } });
    if (2 instanceof rhs) throw 3;
  `;
  runInNewContext(body);
  const missing = run(exact + body, { status: 1 });
  assert.equal(missing.reference.end, "stopped");
  assert.equal(missing.certificateStartup, undefined);
  const flags = ["--host-promise", "ecmascript"];
  assert.equal(run(exact + body, { flags, status: 0 }).certificateStartup.candidateCertifiedNormal, true);
});

test("nonextensible receivers observe live inherited instance methods but cannot add an override", () => {
  const flags = ["--host-promise", "ecmascript", "--host-promise", "native-object-freeze"];
  const body = `
    const key = Symbol.hasInstance;
    const proto = { [key]() { return false; } };
    const rhs = Object.preventExtensions(Object.create(proto));
    if (1 instanceof rhs) throw 1;
    Object.seal(proto);
    Object.defineProperty(proto, key, { value(x) { return this === rhs && x === 1; } });
    if (!(1 instanceof rhs) || (2 instanceof rhs)) throw 2;
    Object.freeze(proto);
    const desc = Object.getOwnPropertyDescriptor(proto, key);
    if (desc.writable || desc.configurable || !(1 instanceof rhs)) throw 3;
  `;
  runInNewContext(body);
  assert.equal(run(exact + body, { flags, status: 0 }).certificateStartup.candidateCertifiedNormal, true);
  for (const name of ["rhs", "proto"]) {
    const attempt = body + `Object.defineProperty(${name}, key, { value: null });`;
    assert.throws(() => runInNewContext(attempt), { name: "TypeError" });
    const result = run(exact + attempt, { flags, status: 1 });
    assert.equal(result.reference.end, "stopped", result.reason);
    assert.equal(result.reference.cause, "engine-error");
    assert.equal(result.certificateStartup, undefined);
  }
});

test("BigInt calls preserve precision, identity, type and truthiness", () => {
  const flags = ["--host-promise", "ecmascript"];
  const source =
    exact +
    `
    const convert = BigInt;
    if (typeof convert !== "function" || convert !== BigInt) throw 1;
    const n = convert("9007199254740993");
    if (typeof n !== "bigint" || !n || convert(0) || n === convert(9007199254740992)) throw 2;
    if (convert(1) === 1 || convert(n) !== n || convert(true) !== convert("1")) throw 3;
    if (n !== convert("0x20000000000001") || "" + n !== "9007199254740993") throw 4;
    if (convert("-18446744073709551617") >= convert("-18446744073709551616")) throw 5;
    if (Object.is(convert("2"), 2) || !Object.is(convert(1), convert("1"))) throw 6;
    if (convert(1) + convert(2) !== convert(3) || convert(2) ** convert(64) !== convert("18446744073709551616")) throw 7;
  `;
  const file = path.join(process.env.TEST_TMPDIR, "bigint.mjs");
  writeFileSync(file, source);
  const native = spawnSync(process.execPath, [file], { encoding: "utf8" });
  assert.ifError(native.error);
  assert.equal(native.status, 0, native.stderr);
  assert.equal(run(source, { flags, status: 0 }).certificateStartup.candidateCertifiedNormal, true);
});

test("BigInt conversion throws for invalid primitives and refuses effectful or unsupported operations", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const call of ['BigInt("1.0")', "BigInt(3.5)", "BigInt(null)", "BigInt()", "new BigInt(1)"]) {
    const result = run(exact + call + ";", { flags, status: 1 });
    assert.equal(result.reference.end, "stopped", call + ": " + result.reason);
    assert.equal(result.reference.cause, "engine-error", call);
    assert.equal(result.certificateStartup, undefined);
  }
  for (const call of ["BigInt({ valueOf() { throw 1; } })", "BigInt(2) ** BigInt(2000000)"]) {
    const refused = run(exact + call + ";", { flags, status: 1 });
    assert.equal(refused.reference.end, "stopped", call + ": " + refused.reason);
    assert.equal(refused.certificateStartup, undefined);
  }
});

test("Map lookup through an alias survives key mutation without coercion", () => {
  const body = `
    const key = { n: 0, toString() { throw 1; } };
    const alias = key;
    const value = { n: 1 };
    const m = new Map([[key, value]]);
    alias.n = 2;
    if (m.get(alias) !== value || !m.has(key) || m.has({ n: 2 })) throw 2;
  `;
  runInNewContext(body);
  const verdict = run(exact + body, { flags: ["--host-promise", "ecmascript"], status: 0 });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("Map updates preserve SameValueZero and live iteration order", () => {
  const body = `
    const first = /same/;
    const alias = first;
    const other = /same/;
    const m = new Map([[first, "old"], [other, "second"], [alias, "first"], [0/0, "nan"], [-0, "zero"]]);
    if (m.get(alias) !== "first" || m.get(other) !== "second" || m.has(/same/)) throw 1;
    if (m.get(0/0) !== "nan" || !m.has(0) || m.get(0) !== "zero") throw 2;
    const values = m.values();
    if (m.set(alias, "new") !== m || m.get(first) !== "new") throw 3;
    m.set(0, "updated zero");
    m.set(0/0, "updated nan");
    const last = {};
    m.set(last, last);
    if (values.next().value !== "new" || values.next().value !== "second") throw 4;
    if (values.next().value !== "updated nan" || values.next().value !== "updated zero") throw 5;
    if (values.next().value !== last || !values.next().done) throw 6;
  `;
  runInNewContext(body);
  const verdict = run(exact + body, { flags: ["--host-promise", "ecmascript"], status: 0 });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("Map refuses unverified key identities and effectful iteration or conversion", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const [body, reason, throws] of [
    ["new Map([[Object, 1]]);", "Map entries require represented keys"],
    ["new Map().get(Object);", "Map.get requires a represented key"],
    ["new Map().has(Object);", "Map.has requires a represented key"],
    ["try { null.x; } catch (e) { new Map().set(e, 1); }", "Map.set requires a represented key"],
    [
      "const a = [[{}, 1]]; a[Symbol.iterator] = () => { throw 1; }; new Map(a);",
      "expected the intrinsic Array iterator",
      true,
    ],
    ["new Map([{get 0() { throw 1; }, 1: 2}]);", "Map entry Get requires an effectful accessor call", true],
    ["new Map([{0: {}, get 1() { throw 1; }}]);", "Map entry Get requires an effectful accessor call", true],
    [
      "const k = { valueOf() { throw 1; } }; BigInt(new Map([[k, k]]).get(k));",
      "BigInt requires primitive conversion",
      true,
    ],
  ]) {
    if (throws)
      assert.throws(
        () => runInNewContext(body),
        (error) => error === 1
      );
    else runInNewContext(body);
    const verdict = run(exact + body, { flags, status: 1 });
    assert.equal(verdict.reference.end, "stopped", body);
    assert.equal(verdict.reference.reason, reason, body);
    assert.equal(verdict.certificateStartup, undefined);
  }
});

test("single move and one-move batch require the same startup evidence", () => {
  for (const [source, status] of [
    [exact, 0],
    [exact + "throw 1;", 1],
  ]) {
    const single = run(source, { status });
    const graph = run(source, { status, batch: true });
    for (const field of ["status", "guarantee", "guarantees", "certificateStartup"]) {
      assert.deepEqual(graph[field], single[field], field);
    }
    assert.equal(graph.reference.end, single.reference.end);
  }
});

for (const [body, end] of [
  ["typeof missingHost;", "stopped"],
  ["throw 1;", "threw"],
  ["null.x;", "stopped"],
  ["while (true) {}", "stopped"],
]) {
  test(`an exact layout must finish entry execution: ${body}`, () => {
    const verdict = run(exact + body, { status: 1 });
    assert.equal(verdict.status, "rejected");
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.equal(verdict.reference.end, end);
    assert.equal(verdict.certificateStartup, undefined);
  });
}

test("a closure can move ahead of a regular-expression literal", () => {
  const source = `
    var pattern = /needle/gi;
    var read = (value) => value.length;
    export { pattern, read };
  `;
  const verdict = run(source, { units: [1], status: 0 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("RegExp constructors preserve slashes within classes and respect escaped brackets", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const pattern of ["[/]", "^[a-z+/]{3}$", "[^/]", "[\\]/]", "[[/]", "[/][x/]", "[/]\\/"]) {
    const spelling = JSON.stringify(pattern);
    const body = `
      const pattern = ${spelling};
      const r = new RegExp(pattern, "i");
      if (r.source !== pattern || r.flags !== "i" || r.lastIndex !== 0) throw 1;
      if (RegExp(pattern).source !== pattern) throw 2;
    `;
    runInNewContext(body);
    const result = run(exact + body, { flags, status: 0 });
    assert.equal(result.certificateStartup.candidateCertifiedNormal, true);
  }
});

test("RegExp construction still declines changed spelling, invalid classes and coercion", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const pattern of ["[/]/", "\\[/", "[/\n]", "[/z-a]", "[/"]) {
    if (pattern === "[/z-a]" || pattern === "[/") assert.throws(() => new RegExp(pattern), SyntaxError);
    else assert.notEqual(new RegExp(pattern).source, pattern);
    const result = run(exact + `new RegExp(${JSON.stringify(pattern)});`, { flags, status: 1 });
    assert.equal(result.reference.reason, "unsupported or invalid RegExp constructor pattern");
    assert.equal(result.certificateStartup, undefined);
  }
  for (const [args, thrown] of [
    ['"[/]", "gg"', { name: "SyntaxError" }],
    ['"[/]", "gi"', null],
    ["{ toString() { throw 1; } }", 1],
    ['"[/]", { toString() { throw 2; } }', 2],
  ]) {
    const body = `new RegExp(${args});`;
    if (thrown === null) assert.equal(runInNewContext(body).flags, "gi");
    else if (typeof thrown === "number") {
      assert.throws(
        () => runInNewContext(body),
        (error) => error === thrown
      );
    } else assert.throws(() => runInNewContext(body), thrown);
    const result = run(exact + body, { flags, status: 1 });
    assert.equal(result.reference.end, "stopped");
    assert.equal(result.certificateStartup, undefined);
  }
});

test("constructing a class does not authorize unsupported execution", () => {
  const body = 'new RegExp("[/]", "i").test("/");';
  assert.equal(runInNewContext(body), true);
  const flags = ["--host-promise", "ecmascript"];
  const result = run(exact + body, { flags, status: 1 });
  assert.equal(result.reference.end, "stopped");
  assert.match(result.reference.reason, /RegExp.test/);
  assert.equal(result.certificateStartup, undefined);
});

test("RegExp treats explicit undefined flags as omitted for string patterns", () => {
  const flags = ["--host-promise", "ecmascript"];
  const source =
    exact +
    `
    const r = new RegExp("cat", void 0);
    if (r.source !== "cat" || r.flags !== "") throw 1;
  `;
  const verdict = run(source, { flags, status: 0 });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);

  // A non-string flags argument can invoke user code during conversion.
  const rejected = run(exact + 'new RegExp("cat", { toString() { throw 1; } });', { flags, status: 1 });
  assert.equal(rejected.reference.end, "stopped");
  assert.match(rejected.reason, /RegExp constructor requires/);
  assert.equal(rejected.certificateStartup, undefined);
});

test("trim strips ECMAScript whitespace at the edges and preserves UTF-16 inside", () => {
  const flags = ["--host-promise", "ecmascript"];
  const source =
    exact +
    String.raw`
    const value = "\ufeff\t\ud800 a\u200b\u2028\u00a0".trim();
    if (value !== "\ud800 a\u200b" || "\n\r ".trim() !== "") throw 1;
  `;
  assert.equal(run(source, { flags, status: 0 }).certificateStartup.candidateCertifiedNormal, true);
  const rejected = run(exact + 'if ("a b".trim() !== "ab") throw 1;', { flags, status: 1 });
  assert.equal(rejected.reference.end, "threw");
  assert.equal(rejected.certificateStartup, undefined);
});

test("RegExp split keeps edge fields, consumes runs, and respects the limit", () => {
  const flags = ["--host-promise", "ecmascript"];
  const source =
    exact +
    String.raw`
    const sep = /\s+/;
    const fields = " \tA\n\u00a0B ".split(sep);
    if (fields.join("|") !== "|A|B|" || sep.lastIndex !== 0) throw 1;
    if ("".split(sep).length !== 1 || "x y z".split(sep, 2).join("-") !== "x-y") throw 1;
  `;
  assert.equal(run(source, { flags, status: 0 }).certificateStartup.candidateCertifiedNormal, true);
  const custom =
    exact +
    String.raw`
    const sep = /\s+/;
    sep[Symbol.split] = () => { throw 1; };
    "x y".split(sep);
  `;
  const rejected = run(custom, { flags, status: 1 });
  assert.equal(rejected.reference.end, "stopped");
  assert.match(rejected.reason, /unsupported RegExp separator/);
  assert.equal(rejected.certificateStartup, undefined);
});

test("global RegExp replacement matches individual literal code units", () => {
  const flags = ["--host-promise", "ecmascript"];
  const body = `
    const spaces = / /g;
    if ("a  b ".replace(spaces, "|") !== "a||b|" || spaces.lastIndex !== 0) throw 1;
    if ("😀éé".replace(/é/g, "xy") !== "😀xyxy") throw 2;
    if ("a-b-c".replace(/-/g, "") !== "abc") throw 3;
  `;
  runInNewContext(body);
  const verdict = run(exact + body, { flags, status: 0 });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("literal replacement rejects other match widths, syntax, substitutions and hooks", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const [body, expected] of [
    ['"ab".replace(/./g, "_")', "__"],
    ['"😀".replace(/😀/g, "_")', "_"],
    ['"ax".replace(/x/g, "[$&]")', "a[x]"],
    ['const r = /x/g; r[Symbol.replace] = () => "hook"; "ax".replace(r, "_")', "hook"],
  ]) {
    assert.equal(runInNewContext(body), expected);
    const verdict = run(exact + body, { flags, status: 1 });
    assert.equal(verdict.reference.end, "stopped", body);
    assert.equal(verdict.reference.reason, "unimplemented host function String.prototype.replace", body);
    assert.equal(verdict.certificateStartup, undefined);
  }
});

test("anchored RegExp captures follow ordered choices, greedy repeats and backtracking", () => {
  const flags = ["--host-promise", "ecmascript"];
  const source =
    exact +
    String.raw`
    if (!/^\d+$/.test("12") || /^\d+$/.test("1A")) throw 4;
    const m = "ab12 3".match(/^(a|ab)(\d{1,4})\s*(\d)([X-Z]+)?$|^$/);
    if (m.length !== 5 || m[1] !== "ab" || m[2] !== "12" || m[3] !== "3" || m[4] !== undefined) throw 1;
    const r = "aab".match(/^((a)|b)+$/);
    if (r[1] !== "b" || r[2] !== undefined) throw 2;
    if ("xy".match(/^x$/) !== null || "123".match(/^(\d+)(\d)$/)[1] !== "12") throw 3;
  `;
  assert.equal(run(source, { flags, status: 0 }).certificateStartup.candidateCertifiedNormal, true);
  const rejected = run(exact + String.raw`"xx".match(/^(x)\1$/);`, { flags, status: 1 });
  assert.equal(rejected.reference.end, "stopped");
  assert.match(rejected.reason, /unsupported RegExp match pattern/);
});

test("anchored matching observes overrides and refuses unmodeled access", () => {
  const flags = ["--host-promise", "ecmascript"];
  const ignored = `const r = /^x$/; Object.defineProperty(r, "flags", { get() { throw 1; } }); "x".match(r);`;
  assert.equal(runInNewContext(ignored)[0], "x");
  assert.equal(run(exact + ignored, { flags, status: 0 }).certificateStartup.candidateCertifiedNormal, true);
  for (const [setup, end] of [
    ["delete proto[Symbol.match];", "stopped"],
    ["proto[Symbol.match] = () => { throw 1; };", "threw"],
    ["Object.setPrototypeOf(r, { get [Symbol.match]() { throw 1; } });", "threw"],
    ["Object.defineProperty(r, 'global', { get() { throw 1; } });", "threw"],
    ["r.lastIndex = { valueOf() { throw 1; } };", "stopped"],
    ["Object.defineProperty(Array.prototype, 'input', { set(v) { throw 1; } });", "stopped"],
  ]) {
    const probe = `const r = /^x$/; const proto = Object.getPrototypeOf(r); ${setup} "x".match(r);`;
    if (end === "threw")
      assert.throws(
        () => runInNewContext(probe),
        (error) => error === 1,
        setup
      );
    const source = exact + probe;
    const verdict = run(source, { flags, status: 1 });
    assert.equal(verdict.reference.end, end, setup + ": " + verdict.reason);
    assert.equal(verdict.certificateStartup, undefined);
  }
});
// Keep mutations of the shared prototypes local to each native control.
function splitStartup(body, thrown, status) {
  const source = String.raw`"use strict"; const sep = /\s+/; ` + body;
  if (thrown === undefined) runInNewContext(source);
  else
    assert.throws(
      () => runInNewContext(source),
      (error) => error === thrown
    );
  return run(exact + source, { flags: ["--host-promise", "ecmascript"], status });
}

test("RegExp instances share a callable @@split that masks an inherited hook", () => {
  const verdict = splitStartup(
    `Object.prototype[Symbol.split] = () => { throw 19; };
     if (sep[Symbol.split] === Object.prototype[Symbol.split]) throw 16;
     if (typeof sep[Symbol.split] !== "function" || sep[Symbol.split] !== /other/[Symbol.split]) throw 18;
     if ("a b".split(sep).join("|") !== "a|b") throw 17;`,
    undefined,
    0
  );
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("direct observation of RegExp @@split cannot certify the wrong branch", () => {
  const verdict = splitStartup('if (typeof sep[Symbol.split] === "function") throw 18;', 18, 1);
  assert.equal(verdict.reference.end, "threw");
  assert.equal(verdict.certificateStartup, undefined);
});

test("a direct intrinsic @@split call stops outside the String.split fast path", () => {
  const verdict = splitStartup('if (sep[Symbol.split]("a b").length !== 2) throw 17;', undefined, 1);
  assert.equal(verdict.reference.end, "stopped");
  assert.match(verdict.reason, /RegExp\.prototype\[Symbol\.split\]/);
  assert.equal(verdict.certificateStartup, undefined);
});

const deleteSplit = "delete Object.getPrototypeOf(/other/)[Symbol.split];";
for (const [label, change, thrown] of [
  ["deleted", deleteSplit, 17],
  ["inherited", "Object.prototype[Symbol.split] = () => { throw 19; };" + deleteSplit, 19],
  ["own override", "sep[Symbol.split] = () => { throw 20; };", 20],
  ["shared override", "Object.getPrototypeOf(/other/)[Symbol.split] = () => { throw 21; };", 21],
]) {
  test(`RegExp split refuses a non-intrinsic @@split: ${label}`, () => {
    const verdict = splitStartup(change + 'if ("a b".split(sep).length !== 2) throw 17;', thrown, 1);
    assert.equal(verdict.reference.end, "stopped");
    assert.match(verdict.reason, /unsupported RegExp separator or prototype/);
    assert.equal(verdict.certificateStartup, undefined);
  });
}

test("an ambient RegExp call cannot use the literal exchange proof", () => {
  const source = `
    var pattern = new RegExp("needle", "gi");
    var read = (value) => value.length;
    export { pattern, read };
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.match(verdict.reason, /startup requires all-outcomes equivalence/);
  const preview = run(source, { units: [1], flags: ["--placement-only"], status: 0 });
  assert.notEqual(preview.guarantee, "all-outcomes");
});

test("a literal record can move ahead of a closure that captures it", () => {
  const source = `
    var code = () => codes.A;
    var codes = { A: "KeyA", B: "KeyB", count: 2, enabled: true };
    export const result = code();
  `;
  const verdict = run(source, { units: [1], status: 0 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("a closure can move ahead of a record with minified booleans", () => {
  const source = `
    var mask = { north: !0, label: "mask", south: !1 };
    var read = () => 7;
    export const result = [mask.north && !mask.south, read()];
  `;
  const verdict = run(source, { units: [1], status: 0 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

const heading = "var heading = [0, -1];";
const readHeading = "var readHeading = () => heading[1];";

for (const [description, first, second] of [
  ["an array of primitive literals can move ahead of a closure that captures it", readHeading, heading],
  ["a closure can move ahead of an array of primitive literals", heading, "var readHeading = () => 7;"],
]) {
  test(description, () => {
    const verdict = run(`${first} ${second} export const result = [heading[1], readHeading()];`, {
      units: [1],
      status: 0,
    });
    assert.equal(verdict.guarantee, "all-outcomes");
    assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  });
}

test("an array that reads the crossed binding cannot use the literal initializer proof", () => {
  const source = `
    var readHeading = () => heading[1];
    var heading = [0, readHeading];
    export const result = heading[1] === readHeading;
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.notEqual(verdict.guarantee, "all-outcomes");
});

test("a negated host call in a record cannot use the literal initializer proof", () => {
  const source = `
    var code = () => codes.A;
    var codes = { A: "KeyA", B: !makeCode() };
    export const result = code();
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.certificateStartup, undefined);
  assert.notEqual(verdict.guarantee, "all-outcomes");
});

test("a record can cross an alias of an initialized binding in another region", () => {
  const source = `
    var implementation = { family: "Virgil" };
    var Fonts = implementation;
    var codes = { A: "KeyA" };
    export const result = [Fonts.family, codes.A];
  `;
  const verdict = run(source, { units: [0, 2], status: 0 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("an initialized alias can move ahead of the closure that captures it", () => {
  const source = `
    var implementation = { family: "Virgil" };
    var readFamily = () => family.family;
    var family = implementation;
    export const result = readFamily();
  `;
  const verdict = run(source, { units: [0, 2], status: 0 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("a closure can move ahead of an initialized alias from another region", () => {
  const source = `
    var implementation = { family: "Virgil" };
    var family = implementation;
    var readSize = () => 7;
    export const result = [family.family, readSize()];
  `;
  const verdict = run(source, { units: [0, 2], status: 0 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("an alias cannot cross the closure initializer that supplies its value", () => {
  const source = `
    var alias = implementation;
    var implementation = () => 7;
    export const result = typeof alias;
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.notEqual(verdict.guarantee, "all-outcomes");
});

test("an alias cannot move past the initializer for its own input", () => {
  const source = `
    var snapshot = codes;
    var codes = { A: "KeyA" };
    export const result = snapshot;
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.notEqual(verdict.guarantee, "all-outcomes");
});

test("two literal record initializers can exchange", () => {
  const source = `
    var first = { label: "first", enabled: true };
    var second = { label: "second", count: 2 };
    export { first, second };
  `;
  const verdict = run(source, { units: [1], status: 0 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("a record initializer cannot exchange with a declaration it reads", () => {
  const source = `
    var snapshot = { selected: target };
    var target = { label: "ready" };
    export { snapshot, target };
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.notEqual(verdict.guarantee, "all-outcomes");
});

test("WeakSet construction retains only the supplied object identities", () => {
  const body = `
    const key = {};
    const xs = [key, key];
    const set = new WeakSet(xs);
    xs[0] = {};
    if (!set.has(key) || set.has(xs[0]) || set.has(1)) throw 1;
    if (new WeakSet().has(key) || new WeakSet(null).has(key)) throw 2;
    if (new WeakSet(xs) === set) throw 3;
  `;
  runInNewContext(body);
  const source = exact + body;
  const missing = run(source, { status: 1 });
  assert.equal(missing.reference.end, "stopped");
  assert.equal(missing.certificateStartup, undefined);
  const flags = ["--host-promise", "ecmascript"];
  const verdict = run(source, { flags, status: 0 });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("integrity changes preserve WeakSet membership and distinguish writable properties", () => {
  const flags = ["--host-promise", "ecmascript", "--host-promise", "native-object-freeze"];
  const body = `
    const key = {};
    const set = new WeakSet([key]);
    set.tag = 1;
    Object.preventExtensions(set);
    if (Object.isExtensible(set) || Object.isSealed(set) || !set.has(key)) throw 1;
    Object.seal(set);
    set.tag = 2;
    if (!Object.isSealed(set) || Object.isFrozen(set) || !set.has(key)) throw 2;
    Object.freeze(set);
    Object.freeze(key);
    if (!Object.isFrozen(set) || set.tag !== 2 || !set.has(key) || set.has({})) throw 3;
  `;
  runInNewContext(body);
  const result = run(exact + body, { flags, status: 0 });
  assert.equal(result.certificateStartup.candidateCertifiedNormal, true);
});

test("WeakSet declines unsupported keys and array reads", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const body of [
    "new WeakSet([3]);",
    "new WeakSet(new Array(4294967295));",
    "const xs = [{}]; Object.defineProperty(xs, '0', { get() { throw 1; } }); new WeakSet(xs);",
    "Object.getPrototypeOf([][Symbol.iterator]()).next = () => { throw 1; }; new WeakSet([{}]);",
  ]) {
    assert.throws(() => runInNewContext(body));
    const refused = run(exact + body, { flags, status: 1 });
    assert.equal(refused.reference.end, "stopped", refused.reason);
    assert.equal(refused.certificateStartup, undefined);
  }
});

test("WeakSet construction cannot skip a replaced adder or iterator", () => {
  const flags = ["--host-promise", "ecmascript"];
  const construct = "new WeakSet(xs);";
  const init = "const xs = [{}];";
  runInNewContext(init + construct);
  for (const target of ["WeakSet.prototype.add", "xs[Symbol.iterator]"]) {
    const body = init + `${target} = () => { throw 42; };` + construct;
    assert.throws(
      () => runInNewContext(body),
      (e) => e === 42
    );
    const refused = run(exact + body, { flags, status: 1 });
    assert.notEqual(refused.reference.end, "normal");
    assert.equal(refused.certificateStartup, undefined);
  }
});

test("a weaker layout refuses even when the source finishes", () => {
  const source = "const a = new WeakMap([]); const b = { k: 2 }; export const result = [a, b];";
  const host = ["--host-promise", "ecmascript"];
  const verdict = run(source, { units: [1], flags: host, status: 1 });
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.guarantee, "up-to-stop");
  assert.match(verdict.allOutcomesFailure.reason, /cannot exchange units 0 and 1/);
  assert.deepEqual(verdict.allOutcomesFailure.namedUnits, [
    { id: 0, source: { module: "entry.mjs", position: 0 }, candidate: { module: "entry.mjs", position: 1 } },
    { id: 1, source: { module: "entry.mjs", position: 1 }, candidate: { module: "worker.mjs", position: 0 } },
  ]);
  const preview = run(source, { units: [1], flags: [...host, "--placement-only"], status: 0 });
  assert.equal(preview.mode, "placement-only");
  assert.equal(preview.certificateStartup, undefined);
  assert.equal(preview.allOutcomesFailure, undefined);
});

test("report every refused adjacent exchange after an exact schedule refusal", () => {
  const source = `
    const first = new WeakMap([]);
    const second = new WeakMap([]);
    const record = { k: 2 };
    export const result = [first, second, record];
  `;
  const host = ["--host-promise", "ecmascript"];
  const control = run(source, { units: [2], flags: host, status: 1 });
  assert.equal(control.allOutcomesFailure.exchangeInventory, undefined);

  const verdict = run(source, { units: [2], flags: [...host, "--report-exchanges"], status: 1 });
  assert.equal(verdict.guarantee, "up-to-stop");
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup, undefined);
  assert.deepEqual(verdict.allOutcomesFailure.exchangeInventory, {
    checked: 2,
    refusals: [
      [1, 2],
      [0, 2],
    ],
    units: [
      { id: 1, source: { module: "entry.mjs", position: 1 }, candidate: { module: "entry.mjs", position: 2 } },
      { id: 2, source: { module: "entry.mjs", position: 2 }, candidate: { module: "worker.mjs", position: 0 } },
      { id: 0, source: { module: "entry.mjs", position: 0 }, candidate: { module: "entry.mjs", position: 1 } },
    ],
  });
});

test("a normal run must establish the selected host premises", () => {
  const verdict = run(exact, { flags: ["--host-promise", "native-array-iteration"], status: 1 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.match(verdict.reason, /do not establish native-array-iteration/);
});

test("keep-going cannot publish an exact layout that stops", () => {
  const verdict = run(exact + "typeof missingHost;", { flags: ["--keep-going"], status: 1 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "stopped");
});

test("reference startup resumes an array callback after a nested builtin", () => {
  const source = exact + "const log = []; [1, 2].forEach(value => log.push(value));";
  const verdict = run(source, { flags: ["--host-promise", "ecmascript"], status: 0 });
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
});

test("reference startup propagates a throw from an array callback", () => {
  const source = exact + "const log = []; [1, 2].forEach(value => { log.push(value); throw value; });";
  const verdict = run(source, { flags: ["--host-promise", "ecmascript"], status: 1 });
  assert.equal(verdict.reference.end, "threw");
  assert.equal(verdict.certificateStartup, undefined);
});
