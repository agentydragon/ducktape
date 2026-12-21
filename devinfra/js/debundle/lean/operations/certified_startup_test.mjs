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
  const move = { source: "entry.mjs", target: "moved.mjs", units, importOrder: [] };
  const imports = { "entry.mjs": ["moved.mjs"] };
  writeFileSync(log, JSON.stringify(batch ? [{ op: "batch", moves: [move], imports }] : [{ ...move, imports }]));
  const child = spawnSync(process.env.OPERATIONS, [...flags, entry, log, out], { encoding: "utf8" });
  assert.ifError(child.error);
  assert.equal(child.status, status, child.stdout + child.stderr);
  assert.equal(existsSync(out), status === 0);
  return JSON.parse(child.stdout);
}

const exact = "const x = 42; export { x };";

test("physical preview reports machine coverage without a startup certificate", () => {
  const preview = run(exact, { flags: ["--placement-only"], status: 0 });
  assert.equal(preview.previewMachineGuarantee, "all-outcomes");
  assert.equal(preview.guarantee, preview.previewMachineGuarantee);
  assert.equal(preview.scope, "files");
  assert.equal(preview.agreement, "preview-observation");
  assert.equal(preview.certificateStartup, undefined);
});

test("certify normal startup in the reference world", () => {
  const verdict = run(exact, { status: 0 });
  assert.equal(verdict.previewMachineGuarantee, undefined);
  assert.equal(verdict.mode, "certified-startup");
  assert.equal(verdict.scope, "files");
  assert.equal(verdict.agreement, "all-budget-checkpoints");
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.deepEqual(verdict.certificateStartup, { end: "normal", world: "reference", candidateCertifiedNormal: true });
  assert.equal(verdict.allOutcomesFailure, undefined);
});

test("super(...arguments) checks the live array iterator next method", () => {
  const flags = ["--host-promise", "ecmascript"];
  const body = `
    class Base { constructor(value) { this.value = value; } }
    class Child extends Base { constructor() { super(...arguments); } }
    if (new Child(42).value !== 42) throw "lost argument";`;
  runInNewContext(body);
  run(exact + body, { flags, status: 0 });

  const changed = `Object.getPrototypeOf([].values()).next = () => { throw "changed"; };` + body;
  assert.throws(
    () => runInNewContext(changed),
    (error) => error === "changed"
  );
  const refused = run(exact + changed, { flags, status: 1 });
  assert.equal(refused.reference.reason, "arguments spread uses a modified array iterator");
});

test("inherited Array.prototype.values boxes a primitive receiver", () => {
  const body = `
    Object.prototype[Symbol.iterator] = [].values;
    let caught = false;
    try { [...1]; } catch { caught = true; }
    if (!caught) throw "spread succeeded";`;
  assert.throws(
    () => runInNewContext(body),
    (error) => error === "spread succeeded"
  );
  const refused = run(exact + body, { flags: ["--host-promise", "ecmascript"], status: 1 });
  assert.equal(refused.reference.end, "stopped");
  assert.equal(refused.startupBlocker, "missing-semantics");
  assert.equal(refused.reference.reason, "Array.prototype.values requires a modeled receiver");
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

test("literal and class members keep their descriptors, home objects and definition order", () => {
  const body = `
    let order = "";
    function note(step) { order += step; return "m"; }
    const parent = { m() { return "L"; } };
    const literal = {
      __proto__: parent,
      [note("l")]() { return super.m(); },
      get x() { return this.m(); },
      set x(v) { order += v; }
    };
    class Base {
      m() { return "P"; }
      static m() { return "S"; }
    }
    class Child extends Base {
      field = note("i");
      [note("p")]() { return super.m(); }
      get x() { return this.m(); }
      set x(v) { order += v; }
      static field = note("f");
      static { note("b"); }
      static [note("s")]() { return super.m(); }
      static set x(v) { order += v; }
      static get x() { return this.m(); }
    }
    function check(target, enumerable) {
      const m = Object.getOwnPropertyDescriptor(target, "m");
      const x = Object.getOwnPropertyDescriptor(target, "x");
      if (m.enumerable !== enumerable || !m.writable || !m.configurable || m.value.name !== "m") throw 1;
      if (x.enumerable !== enumerable || !x.configurable || "writable" in x || "value" in x) throw 2;
      if (x.get.name !== "get x" || x.set.name !== "set x") throw 3;
    }
    check(literal, true);
    check(Child.prototype, false);
    check(Child, false);
    const keys = Object.keys(literal);
    if (keys.length !== 2 || keys[0] !== "m" || keys[1] !== "x") throw 4;
    if (Object.keys(Child.prototype).length !== 0 || Object.keys(Child).length !== 1) throw 5;
    if (order !== "lpsfb") throw 6;
    const instance = new Child();
    literal.x = literal.x;
    instance.x = instance.x;
    Child.x = Child.x;
    if (order !== "lpsfbiLPS") throw 7;
  `;
  runInNewContext(body);
  run(exact + body, { flags: ["--host-promise", "ecmascript"], status: 0 });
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

test("BigInt shifts sign-extend and arithmetic respects the magnitude limit", () => {
  const flags = ["--host-promise", "ecmascript"];
  const source =
    exact +
    `
    const count = 1n << 80n;
    if ((-5n >> 1n) !== -3n || (-5n << -1n) !== -3n) throw 1;
    if ((-3n >> count) !== -1n || (3n >> count) !== 0n || (0n << -count) !== 0n) throw 2;
    const edge = 1n << 1048575n;
    if (edge !== 2n ** 1048575n || -edge !== (-2n) ** 1048575n) throw 3;
    if ((1n << 524287n) * (1n << 524288n) !== edge) throw 4;
    if ((edge * 0n) !== 0n || ((-1n) ** count) !== 1n) throw 5;
  `;
  const native = spawnSync(process.execPath, ["--input-type=module", "-e", source], { encoding: "utf8" });
  assert.equal(native.status, 0, native.stderr);
  assert.equal(run(source, { flags, status: 0 }).certificateStartup.end, "normal");
  for (const expression of [
    "1n << 1048576n",
    "2n ** 1048576n",
    "(1n << 530000n) * (1n << 530000n)",
    "((1n << 524288n) - 1n) * ((1n << 524289n) - 1n)",
    "(1n << 1048575n) + (1n << 1048575n)",
  ]) {
    const refused = run(exact + expression + ";", { flags, status: 1 });
    assert.match(refused.reason, /BigInt .*exceeds the modeled size/, expression);
    assert.equal(refused.certificateStartup, undefined);
  }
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

test("RegExp constructors decline syntax newer than the pinned Node dialect", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const [pattern, options] of [
    ["(?i:x)", ""],
    ["(?i:a/b)", "i"],
    ["(?i:a\\/b)", "g"],
    ["(?<n>a)|(?<n>b)", "g"],
    ["(?:(?<n>a)|(?<\\u006e>b))", "i"],
  ]) {
    assert.throws(() => new RegExp(pattern, options), SyntaxError);
    const body = `new RegExp(${JSON.stringify(pattern)}, ${JSON.stringify(options)});`;
    const result = run(exact + body, { flags, status: 1 });
    assert.equal(result.reference.end, "stopped");
    assert.equal(result.reference.reason, "unsupported or invalid RegExp constructor pattern");
    assert.equal(result.certificateStartup, undefined);
  }
  for (const pattern of ["(?<n>a)|(?<m>b)", "(?<=x)(?:y)", "[(?i:x)]", "\\(?i:x\\)"]) {
    const body = `new RegExp(${JSON.stringify(pattern)});`;
    runInNewContext(body);
    assert.equal(run(exact + body, { flags, status: 0 }).certificateStartup.candidateCertifiedNormal, true);
  }
});

test("RegExp constructors escape slashes and line terminators once, respecting class boundaries", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const pattern of ["/", "a/b", "[/]/", "\\[/", "[\\]/]/", "\\\\/", "\\//", "///", "a/😀", "[/\n]"]) {
    const expected = new RegExp(pattern).source;
    const body = `
      const pattern = ${JSON.stringify(pattern)};
      const re = new RegExp(pattern, "g");
      if (re.source !== ${JSON.stringify(expected)} || re.flags !== "g" || re.lastIndex !== 0) throw 1;
      if (RegExp(re.source).source !== re.source) throw 2;
    `;
    runInNewContext(body);
    const result = run(exact + body, { flags, status: 0 });
    assert.equal(result.certificateStartup.candidateCertifiedNormal, true);
  }
});

test("RegExp construction still declines invalid classes and coercion", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const pattern of ["[/z-a]", "[/"]) {
    assert.throws(() => new RegExp(pattern), SyntaxError);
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

test("Unicode RegExp construction reflects flags in native order", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const mode of ["u", "gu", "ug"]) {
    const source = "^[\\p{L}\\P{scx=Grek}\\u{1F642}]+$";
    const expected = new RegExp(source, mode);
    const body = `
      const source = ${JSON.stringify(source)};
      const r = new RegExp(source, "${mode}");
      if (r.source !== source || r.flags !== "${expected.flags}" || !r.unicode || r.unicodeSets) throw 1;
      if (r.global !== ${expected.global} || r.lastIndex !== 0 || RegExp(source, "${mode}").flags !== r.flags) throw 2;
    `;
    runInNewContext(body);
    const result = run(exact + body, { flags, status: 0 });
    assert.equal(result.certificateStartup.candidateCertifiedNormal, true);
  }
});

test("invalid Unicode patterns and unsupported flags do not certify", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const pattern of [
    "\\p{letter}",
    "\\P{RGI_Emoji}",
    "\\p{sc=Hrkt}",
    "\\p{Script_Extensions=Katakana_Or_Hiragana}",
    "[\\p{L}-z]",
    "\\u{110000}",
    "\\a",
    "(?i:a)",
    "(?<x>a)|(?<x>b)",
  ]) {
    assert.throws(() => new RegExp(pattern, "ug"), SyntaxError);
    const body = `RegExp(${JSON.stringify(pattern)}, "ug");`;
    const result = run(exact + body, { flags, status: 1 });
    assert.equal(result.reference.reason, "unsupported or invalid RegExp constructor pattern");
    assert.equal(result.certificateStartup, undefined);
  }
  for (const mode of ["uu", "ugu", "uv", "v", "iu"]) {
    const result = run(exact + `new RegExp("a", "${mode}");`, { flags, status: 1 });
    assert.equal(result.reference.reason, "unsupported RegExp constructor flags");
    assert.equal(result.certificateStartup, undefined);
  }
});

test("Unicode flags keep otherwise supported matchers out of certified startup", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const body of [
    'RegExp("cat", "u").test("cat");',
    'new RegExp("[a-z]+", "gu").exec("cat");',
    '"x=cat".match(RegExp("x=([^;]+)", "u"));',
    '"cat".replace(RegExp("\\\\bcat\\\\b", "u"), "dog");',
    '"cat".replace(RegExp("[a]", "ug"), "b");',
    '"a b".split(RegExp("\\\\s+", "u"));',
  ]) {
    runInNewContext(body);
    const result = run(exact + body, { flags, status: 1 });
    assert.equal(result.reference.end, "stopped");
    assert.doesNotMatch(result.reference.reason, /constructor/);
    assert.equal(result.certificateStartup, undefined);
  }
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
  assert.equal(rejected.startupBlocker, "source-throw");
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

test("single-unit replacements expand dollars and whole matches once in input order", () => {
  const body = String.raw`
    const punctuation = /[\\^$.[\]]/g;
    if ("a^$.[b]\\c".replace(punctuation, "\\$&") !== "a\\^\\$\\.\\[b\\]\\\\c") throw 1;
    if (punctuation.lastIndex !== 0 || "none".replace(punctuation, "$&!") !== "none") throw 2;
    if ("aab".replace(/[ab]/g, "$&-$$-$&") !== "a-$-aa-$-ab-$-b") throw 3;
    if ("ax".replace(/x/g, "[$&]") !== "a[x]") throw 4;
    if ("$$".replace(/\$/g, "$$$&") !== "$$$$") throw 5;
    if ("aa".replace(/a/g, "aa$&") !== "aaaaaa") throw 6;
    if ("x".replace(/x/g, "$$&") !== "$&") throw 7;
    if ("-^-".replace(/[\-\^]/g, "$&.") !== "-.^.-.") throw 8;
    if ("\ud800x😀x".replace(/x/g, "\udc00$&") !== "\ud800\udc00x😀\udc00x") throw 9;
    if ("".replace(/x/g, "$&!") !== "") throw 10;
    if ("a/b".replace(new RegExp("[/]", "g"), "<$&>") !== "a</>b") throw 11;
  `;
  runInNewContext(body);
  const flags = ["--host-promise", "ecmascript"];
  assert.equal(run(exact + body, { flags, status: 0 }).certificateStartup.candidateCertifiedNormal, true);
  const wrong = run(exact + 'if ("ax".replace(/x/g, "$$&") !== "ax") throw 1;', { flags, status: 1 });
  assert.equal(wrong.reference.end, "threw");
  assert.equal(wrong.certificateStartup, undefined);
});

test("literal dollars survive at the end and before non-substitution characters", () => {
  const flags = ["--host-promise", "ecmascript"];
  const body = `
    if ("ab".replace(/ab/g, "$)") !== "$)") throw 1;
    if ("ax".replace(/(x)/g, "$") !== "a$") throw 2;
    if ("none".replace(/(x)/g, "$1$") !== "none") throw 3;
    if ("ab".replace(/(ab)/g, "$)$1$") !== "$)ab$") throw 4;
    if ("xx".replace(/x/g, "$x$$$&") !== "$x$x$x$x") throw 5;
  `;
  runInNewContext(body);
  assert.equal(run(exact + body, { flags, status: 0 }).certificateStartup.candidateCertifiedNormal, true);
});

test("whole-word replacement charges UTF-16 output including copied separators", () => {
  const flags = ["--host-promise", "ecmascript"];
  const dense = "x ".repeat(32);
  const astral = "😀".repeat(2047) + "a";
  // Each hit and its following space use exactly 4096 UTF-16 units.
  for (const [pattern, text, replacement, status] of [
    [/\bx\b/g, dense, astral, 0],
    [/\bx\b/g, dense + "!", astral, 1],
    [/\bx\b/g, dense + "x", astral, 1],
    [/\bx\b/, dense + "x", astral, 0],
    [/\bx\b/g, " ".repeat(4095) + "x", astral, 0],
    [/\bx\b/g, " ".repeat(4097), "", 1],
    [/\bx\b/g, "y", "😀".repeat(2048) + "!", 1],
    [new RegExp("\\b" + "x".repeat(253) + "\\b", "g"), "y", "", 1],
  ]) {
    const length = text.replace(pattern, replacement).length;
    const body = `if ("${text}".replace(${pattern}, "${replacement}").length !== ${length}) throw 1;`;
    const verdict = run(exact + body, { flags, status });
    if (status === 0) assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    else {
      assert.equal(verdict.reference.reason, "unimplemented host function String.prototype.replace");
      assert.equal(verdict.certificateStartup, undefined);
    }
  }
});

test("global capture replacement commits to the first matching alternative and resets the slot", () => {
  const flags = ["--host-promise", "ecmascript"];
  const body = String.raw`
    const r = /pre(x)end|y/g;
    if ("yprexendy".replace(r, "[$1/$&]") !== "[/y][x/prexend][/y]" || r.lastIndex !== 0) throw 1;
    if ("ab".replace(/a|(ab)/g, "<$1>") !== "<>b") throw 2;
    if ("ab".replace(/(ab)|a/g, "<$1>") !== "<ab>") throw 3;
    if ("ax".replace(/(x)/g, "$1!") !== "ax!") throw 4;
    if ("xx".replace(/(x)/g, "$$1-$$$1") !== "$1-$x$1-$x") throw 5;
    if ("(a|b)\\".replace(/\((a\|b)\)|\\/g, "<$1>") !== "<a|b><>") throw 6;
    if ("$\ud800x".replace(/(\$)|x/g, "$1$1") !== "$$\ud800") throw 7;
    if ("ababa".replace(/(ab)/g, "") !== "a" || "ax".replace(r, "$1") !== "ax") throw 8;
    if ("xy".replace(/(x)|y/g, "x$1") !== "xxx") throw 9;
  `;
  runInNewContext(body);
  assert.equal(run(exact + body, { flags, status: 0 }).certificateStartup.candidateCertifiedNormal, true);
  const stale = run(exact + 'if ("xy".replace(/(x)|y/g, "$1") !== "xx") throw 1;', { flags, status: 1 });
  assert.equal(stale.reference.end, "threw");
  assert.equal(stale.certificateStartup, undefined);
});

test("lazy dots stop at the first eligible literal assertion and leave it unconsumed", () => {
  const body = String.raw`
    const r = /(x).*?(?=z)/g;
    if ("xz-xaz-xbbz".replace(r, "[$1:$&]") !== "[x:x]z-[x:xa]z-[x:xbb]z" || r.lastIndex !== 0) throw 1;
    if ("xzz".replace(/(x).+?(?=z)/g, "[$&]") !== "[xz]z") throw 2;
    if ("xz".replace(/(x).+?(?=z)/g, "") !== "xz") throw 3;
    if ("xy".replace(/(x).*?(?=!)|x/g, "<$1>") !== "<>y") throw 4;
    if ("xaaab".replace(/(x).*?(?=aab)/g, "[$&]") !== "[xa]aab") throw 5;
    if ("Axa\\(Bz\\]".replace(/(A).*?(?=\\\()|B.+?(?=\\\])/g, "<$1>") !== "<A>\\(<>\\]") throw 6;
    if ("x\ud800zx😀z".replace(r, "[$&]") !== "[x\ud800]z[x😀]z") throw 7;
    const lines = "x\nzx\rzx\u2028zx\u2029z";
    if (lines.replace(r, "bad") !== lines || lines.replace(/(x).+?(?=z)/g, "bad") !== lines) throw 8;
    if ("xz".replace(/(x).*?(?=z)|z/g, "<$1>") !== "<x><>") throw 9;
  `;
  runInNewContext(body);
  const flags = ["--host-promise", "ecmascript"];
  assert.equal(run(exact + body, { flags, status: 0 }).certificateStartup.candidateCertifiedNormal, true);
});

test("capture replacement shares its expansion budget across input and template", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const [pattern, text, template] of [
    [/(x)/g, "x".repeat(4096), "$1"],
    [/(^|[^z])y/g, "x".repeat(4095) + "y", "<$1>"],
    [/(x)/g, "a".repeat(4095) + "x", "$&$1".repeat(16)],
    [/(x)/g, "a".repeat(1023) + "x", "$1".repeat(128)],
  ]) {
    const expected = text.replace(pattern, template);
    const body = `if ("${text}".replace(${pattern}, "${template}") !== "${expected}") throw 1;`;
    const result = run(exact + body, { flags, status: 0 });
    assert.equal(result.certificateStartup.candidateCertifiedNormal, true);
  }
  for (const [n, width] of [
    [4097, 0],
    [4096, 65],
    [1024, 257],
  ]) {
    const body = `"${"a".repeat(n)}".replace(/(x)/g, "${"b".repeat(width)}");`;
    const result = run(exact + body, { flags, status: 1 });
    assert.equal(result.reference.reason, "unimplemented host function String.prototype.replace");
    assert.equal(result.certificateStartup, undefined);
  }
});

test("the lazy search budget declines a whole request before scanning", () => {
  const flags = ["--host-promise", "ecmascript"];
  // The fixed prefix costs one comparison and each possible suffix costs two.
  // n * (1 + 2n) first exceeds the search limit at 724 UTF-16 units.
  for (const n of [723, 724]) {
    const input = "b".repeat(n - 2) + "az";
    const body = `if ("${input}".replace(/(a).*?(?=z)/g, "$1!") !== "${input.slice(0, -1)}!z") throw 1;`;
    runInNewContext(body);
    const verdict = run(exact + body, { flags, status: n === 723 ? 0 : 1 });
    if (n === 723) assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
    else {
      assert.equal(verdict.reference.end, "stopped");
      assert.equal(verdict.reference.reason, "unimplemented host function String.prototype.replace");
      assert.equal(verdict.certificateStartup, undefined);
    }
  }
});

test("a dangling pattern escape fails at construction", () => {
  const body = String.raw`new RegExp("(x)\\", "g");`;
  assert.throws(() => runInNewContext(body), { name: "SyntaxError" });
  const verdict = run(exact + body, { flags: ["--host-promise", "ecmascript"], status: 1 });
  assert.equal(verdict.reference.end, "stopped");
  assert.equal(verdict.reference.reason, "unsupported or invalid RegExp constructor pattern");
});

test("replacement declines other matchers, substitutions and observable dispatch", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const [body, expected] of [
    ['"ab".replace(/./g, "_")', "__"],
    ['"😀".replace(/😀/g, "_")', "_"],
    ['"ax".replace(/(?:)/g, "[$&]")', "[]a[]x[]"],
    ['"ax".replace(/[^x]/g, "[$&]")', "[a]x"],
    ['"a/b".replace(new RegExp("[^/]", "g"), "<$&>")', "<a>/<b>"],
    ['"ax".replace(/[a-z]/g, "[$&]")', "[a][x]"],
    [String.raw`"a1".replace(/[\d]/g, "[$&]")`, "a[1]"],
    ['"ax".replace(/(x)/g, "$0")', "a$0"],
    ['"ax".replace(/(x)/g, "$01")', "ax"],
    ['"ax".replace(/(x)/g, "$10")', "ax0"],
    ['"ax".replace(/(x)/g, "$12")', "ax2"],
    ['"ax".replace(/(x)/g, "$2")', "a$2"],
    ['"ax".replace(/(x)/g, "$<name>")', "a$<name>"],
    ['"ax".replace(/(x)|/g, "<$1>")', "<>a<x><>"],
    ['"ax".replace(/()x/g, "<$1>")', "a<>"],
    ['"ax".replace(/((x))/g, "$1")', "ax"],
    ['"ax".replace(/(a)|(x)/g, "$1")', "a"],
    ['"ax".replace(/(a)|[x]/g, "$1")', "a"],
    [String.raw`"ax".replace(/(\x78)/g, "<$1>")`, "a<x>"],
    [String.raw`"xx".replace(/(x)\1/g, "$1")`, "x"],
    [String.raw`"a1".replace(/(a)|\d/g, "<$1>")`, "<a><>"],
    ['"xz".replace(/(x).*(?=z)/g, "<$1>")', "<x>z"],
    ['"xz".replace(/(x).*?(?!z)/g, "<$1>")', "<x>"],
    ['"xz".replace(/(x).*?(?=)/g, "<$1>")', "<x>z"],
    ['"xz".replace(/(x).*?(?=z)z/g, "<$1>")', "<x>"],
    ['"xz".replace(/(x).*?(?=a|z)/g, "<$1>")', "<x>z"],
    [String.raw`"x1".replace(/(x).*?(?=\d)/g, "<$1>")`, "<x>1"],
    ['"xz".replace(/(x).*?(?=z)/gs, "<$1>")', "<x>z"],
    ['"ax".replace(/(x)/i, "$1")', "ax"],
    ['const r = /(x)/g; r.exec = () => null; "ax".replace(r, "$1!")', "ax"],
    [
      `const r = /(x)/g;
       const replace = "ax".replace;
       replace.call("ax", r, (r[Symbol.replace] = () => "hook", "$1"))`,
      "hook",
    ],
    ['const r = /(x)/g; r.lastIndex = 1; "xx".replace(r, "$1!") + r.lastIndex', "x!x!0"],
    ['"ax".replace(/x/g, "$1")', "a$1"],
    ['"none".replace(/x/g, "$1")', "none"],
    ['"ax".replace(/x/g, "$`")', "aa"],
    [`"xa".replace(/x/g, "$'")`, "aa"],
    ['"ax".replace(/x/g, "$<name>")', "a$<name>"],
    ['const r = /x/g; r.lastIndex = 1; "xx".replace(r, "$&!") + r.lastIndex', "x!x!0"],
    ['const r = /x/g; r[Symbol.replace] = () => "hook"; "ax".replace(r, "_")', "hook"],
    ['const r = /x/g; r.exec = () => null; "ax".replace(r, "$&!")', "ax"],
    ['const r = /x/g; Object.getPrototypeOf(r).exec = () => null; "ax".replace(r, "$&!")', "ax"],
    ['"ax".replace(/x/g, () => "called")', "acalled"],
  ]) {
    assert.equal(runInNewContext(body), expected);
    const verdict = run(exact + body, { flags, status: 1 });
    assert.equal(verdict.reference.end, "stopped", body);
    assert.equal(verdict.reference.reason, "unimplemented host function String.prototype.replace", body);
    assert.equal(verdict.certificateStartup, undefined);
  }
});

test("even a miss cannot hide a non-writable lastIndex or a throwing exec getter", () => {
  const flags = ["--host-promise", "ecmascript"];
  for (const setup of [
    'Object.defineProperty(r, "lastIndex", { writable: false });',
    'Object.defineProperty(r, "exec", { get() { throw new TypeError(); } });',
  ]) {
    const body = `const r = /x/g; ${setup} "none".replace(r, "$&");`;
    assert.throws(() => runInNewContext(body), { name: "TypeError" });
    const verdict = run(exact + body, { flags, status: 1 });
    assert.equal(verdict.reference.end, "stopped");
    assert.equal(verdict.reference.reason, "unimplemented host function String.prototype.replace");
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

test("an unsupported RegExp binding takes priority over a weak layout proof", () => {
  const source = `
    var pattern = new RegExp("needle", "gi");
    var read = (value) => value.length;
    export { pattern, read };
  `;
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.status, "rejected");
  assert.equal(verdict.reason, "reference startup stopped at schedule position 0: unsupported host reference RegExp");
  assert.notEqual(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.certificateStartup, undefined);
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

test("WeakSet.prototype.add inserts an object once and returns the set", () => {
  const body = `
    const a = {};
    const b = {};
    const set = new WeakSet();
    if (set.add(a) !== set || set.add(a) !== set) throw 1;
    if (!set.has(a) || set.has(b)) throw 2;
    let rejected = 0;
    try { set.add(1); } catch (e) { rejected++; }
    try { set.add("k"); } catch (e) { rejected++; }
    try { set.add(null); } catch (e) { rejected++; }
    try { set.add(undefined); } catch (e) { rejected++; }
    try { set.add(Symbol.for("r")); } catch (e) { rejected++; }
    if (rejected !== 5 || set.has(b)) throw 3;
  `;
  runInNewContext(body);
  const flags = ["--host-promise", "ecmascript"];
  const verdict = run(exact + body, { flags, status: 0 });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  const symbol = run(exact + "new WeakSet().add(Symbol());", { flags, status: 1 });
  assert.equal(symbol.reference.end, "stopped", symbol.reason);
});

test("a Set built from an array with holes reads each hole as undefined", () => {
  const body = `
    const set = new Set([, -0, , 1]);
    if (set.size !== 3 || !set.has(undefined) || !set.has(0) || !set.has(1)) throw 1;
    const values = [];
    set.forEach((value) => values.push(value));
    if (values[0] !== undefined || !Object.is(values[1], 0) || values[2] !== 1) throw 2;
  `;
  runInNewContext(body);
  const flags = ["--host-promise", "ecmascript"];
  const verdict = run(exact + body, { flags, status: 0 });
  assert.equal(verdict.certificateStartup.candidateCertifiedNormal, true);
  // The iterator reads a hole through the prototype chain, so an inherited index is not undefined.
  const inherited = run(exact + 'Object.prototype[0] = "inherited"; new Set([, 1]);', { flags, status: 1 });
  assert.equal(inherited.reference.end, "stopped");
  assert.equal(inherited.reference.reason, "Set requires a dense array of primitive data");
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

function located(source, units) {
  return units.map(({ source: { range, ...location }, ...unit }) => ({
    ...unit,
    source: location,
    code: source.slice(...range),
  }));
}

test("a primitive throw across a fresh binding certifies only the preview", () => {
  const source = "throw 17; const hidden = true;";
  const preview = run(source, { units: [1], flags: ["--placement-only"], status: 0 });
  assert.equal(preview.reference.end, "threw");
  assert.equal(preview.guarantee, "up-to-stop");
  assert.equal(preview.previewMachineGuarantee, "up-to-stop");
  assert.equal(preview.certificateStartup, undefined);
  const verdict = run(source, { units: [1], status: 1 });
  assert.equal(verdict.reference.end, "threw");
  assert.equal(verdict.previewMachineGuarantee, undefined);
});

test("a weaker layout refuses even when the source finishes", () => {
  const source = "/*😀*/const a = new WeakMap([]), b = { k: 2 }; export const result = [a, b];";
  const host = ["--host-promise", "ecmascript"];
  const verdict = run(source, { units: [1], flags: host, status: 1 });
  assert.equal(verdict.previewMachineGuarantee, undefined);
  assert.equal(verdict.reference.end, "normal");
  assert.equal(verdict.guarantee, "up-to-stop");
  assert.equal(verdict.startupBlocker, "schedule-proof");
  assert.match(verdict.allOutcomesFailure.reason, /cannot exchange units 0 and 1/);
  assert.deepEqual(located(source, verdict.allOutcomesFailure.namedUnits), [
    {
      id: 0,
      code: "a = new WeakMap([])",
      source: { module: "entry.mjs", position: 0 },
      candidate: { module: "entry.mjs", position: 1 },
    },
    {
      id: 1,
      code: "b = { k: 2 }",
      source: { module: "entry.mjs", position: 1 },
      candidate: { module: "moved.mjs", position: 0 },
    },
  ]);
  const preview = run(source, { units: [1], flags: [...host, "--placement-only"], status: 0 });
  assert.equal(preview.mode, "placement-only");
  assert.equal(preview.certificateStartup, undefined);
  assert.equal(preview.allOutcomesFailure, undefined);
  assert.equal(preview.guarantee, "up-to-stop");
  assert.equal(preview.previewMachineGuarantee, "up-to-stop");
});

test("report the refused adjacent exchange and the untested suffix", () => {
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
  assert.equal(verdict.allOutcomesFailure.reason, control.allOutcomesFailure.reason);
  assert.match(verdict.allOutcomesFailure.reason, /cannot exchange units 1 and 2/);
  assert.deepEqual(verdict.allOutcomesFailure.namedUnits, control.allOutcomesFailure.namedUnits);
  const { units, ...inventory } = verdict.allOutcomesFailure.exchangeInventory;
  assert.deepEqual(
    { ...inventory, units: located(source, units) },
    {
      checked: 1,
      refusals: [[1, 2]],
      untested: [[0, 2]],
      units: [
        {
          id: 1,
          code: "second = new WeakMap([])",
          source: { module: "entry.mjs", position: 1 },
          candidate: { module: "entry.mjs", position: 2 },
        },
        {
          id: 2,
          code: "record = { k: 2 }",
          source: { module: "entry.mjs", position: 2 },
          candidate: { module: "moved.mjs", position: 0 },
        },
        {
          id: 0,
          code: "first = new WeakMap([])",
          source: { module: "entry.mjs", position: 0 },
          candidate: { module: "entry.mjs", position: 1 },
        },
      ],
    }
  );
});

test("count the successful crossing before the refusal without naming it as a failure", () => {
  const source = `
    const first = new WeakMap([]);
    const second = new WeakMap([]);
    const scalar = 1;
    const record = { k: 2 };
    export const result = [first, second, scalar, record];
  `;
  const verdict = run(source, {
    units: [3],
    flags: ["--host-promise", "ecmascript", "--report-exchanges"],
    status: 1,
  });
  const { namedUnits, exchangeInventory } = verdict.allOutcomesFailure;
  assert.deepEqual(
    namedUnits.map((unit) => unit.id),
    [1, 3]
  );
  const { units, ...inventory } = exchangeInventory;
  assert.deepEqual(inventory, { checked: 2, refusals: [[1, 3]], untested: [[0, 3]] });
  assert.deepEqual(units.slice(0, 2), namedUnits);
  assert.deepEqual(
    units.map((unit) => unit.id),
    [1, 3, 0]
  );
});

test("a normal run must establish the selected host premises", () => {
  const verdict = run(exact, { flags: ["--host-promise", "native-array-iteration"], status: 1 });
  assert.equal(verdict.guarantee, "all-outcomes");
  assert.equal(verdict.reference.end, "normal");
  assert.match(verdict.reason, /do not establish native-array-iteration/);
});

test("an absence promise guards one linked root key and leaves other slots writable", () => {
  const flags = ["--host-promise", "ecmascript", "--host-promise", "object-prototype-own-absent:locked"];
  const setup = "const root = Object.getPrototypeOf({}); const alias = root;";
  const writable = setup + "alias.hasOwnProperty = 7; if ({}.hasOwnProperty !== 7) throw 1;";
  runInNewContext(writable);
  assert.equal(run(exact + writable, { flags, status: 0 }).certificateStartup.candidateCertifiedNormal, true);

  const present = run(exact, {
    flags: [...flags, "--host-promise", "object-prototype-own-absent:toString"],
    status: 1,
  });
  assert.equal(present.reference.end, "normal");
  assert.match(present.reason, /initially absent.*object-prototype-own-absent:toString/);
  assert.equal(present.certificateStartup, undefined);

  for (const write of [
    "alias.locked = 7;",
    'Object.defineProperty(alias, "locked", { value: undefined, configurable: true });',
  ]) {
    const temporary = setup + write + 'if (!("locked" in {})) throw 1; delete alias.locked;';
    runInNewContext(temporary);
    const control = run(exact + temporary, { flags: ["--host-promise", "ecmascript"], status: 0 });
    assert.equal(control.certificateStartup.candidateCertifiedNormal, true);
    const refused = run(exact + temporary, { flags, status: 1 });
    assert.equal(refused.reference.cause, "promise-violated");
    assert.equal(refused.reference.reason, "object-prototype-own-absent:locked");
    assert.equal(refused.certificateStartup, undefined);
  }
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
