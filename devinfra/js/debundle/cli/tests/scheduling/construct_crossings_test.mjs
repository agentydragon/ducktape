import assert from "node:assert/strict";
import { existsSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

const standardBuiltins = { builtins: ["ecmascript"] };

// Move the prefix and the array together. Only the array crosses the statement.
// Run each order in a fresh Node process, even when the checker publishes nothing.
function compare(prefix, statement, element, result, before, after, mustAccept = false, flags = []) {
  const array = `const moved = [${element}];`;
  const expose = `export const observed = [moved, ${result}];`;
  const source = [...prefix, statement, array, expose].join("\n");
  const selected = [...prefix, array].map((text) => {
    const declaration = text.match(/^\s*(?:const|let|var|class|function)\s+([\w$]+)/);
    const bindings = declaration ? [declaration[1]] : [];
    bindings.push(...[...text.matchAll(/,\s*([\w$]+)\s*=/g)].map((match) => match[1]));
    return { match: text, bindings, ...(bindings.length ? {} : { claimStatement: true }) };
  });
  const { entry, out, verdict } = runSelectorSpec({
    source,
    owners: [{ name: "moved", sourceMatches: selected }],
    host: flags?.builtins ? flags : undefined,
    mode: "equivalence_only",
    expectedExit: mustAccept ? 0 : 1,
  });
  const reordered = path.join(path.dirname(entry), "early.mjs");
  writeFileSync(reordered, [...prefix, array, statement, expose].join("\n"));
  const original = observeModule(entry);
  assert.deepEqual(original, before);
  assert.deepEqual(observeModule(reordered), after);

  if (mustAccept) {
    assert.deepEqual(original, after);
    assert.equal(verdict.guarantee, "all_outcomes");
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), original);
  } else {
    assert.ok(verdict.refusal?.scheduleFailure, verdict.reason);
    assert.equal(existsSync(out), false);
  }
}

const base = ["const src = { a: 1 };", "const alias = src;"];
const value = (element, result) => ({ output: "", exports: { observed: [[element], result] } });
const write = "alias.a = 2";
function pair(statement, result, initial, mutation, before, after, setup = []) {
  const prefix = base.concat(setup);
  const name = [...setup, statement].join(" ");
  test(`independent: ${name}`, () => {
    const unchanged = value(1, initial);
    compare(prefix, statement, "1", result, unchanged, unchanged, true);
  });
  test(`alias: ${name}`, () => {
    compare(prefix, statement, mutation, result, before, after);
  });
}

for (const [statement, result, setup] of [
  ["const { a: r } = src;", "r"],
  ["const [r] = [src.a];", "r"],
  ["const r = { ...src };", "r.a"],
  ["const r = [...[src.a]];", "r[0]"],
  ["const r = new K();", "r.a", ["class K { constructor(){ this.a=src.a; } }"]],
  ["const r = new K();", "r.a", ["class K { a=src.a; }"]],
  ["const r = new K();", "r.a", ["class Parent { a=src.a; }", "class K extends Parent {}"]],
  ["class K { static { this.a=src.a; } }", "K.a"],
  ["const r = ({get a(){ return src.a; }}).a;", "r"],
])
  pair(statement, result, 1, write, value(2, 1), value(2, 2), setup);

pair('const r = "a" in src;', "r", true, "delete alias.a", value(true, true), value(true, false));
pair("const r = delete src.a;", "r", true, "alias.a === 1", value(false, true), value(true, true));
pair("const r = src.a instanceof K;", "r", false, "alias.a = new K()", value({}, false), value({}, true), [
  "class K {}",
]);
pair("src.b ??= 2;", "src.b", 2, "alias.b === 2", value(true, 2), value(false, 2));

const loop = "for (let i = 0; i < 1; i++) { src.a++; }";
for (const statement of [loop, `(() => { ${loop} })();`]) {
  pair(statement, "src.a", 2, "alias.a", value(2, 2), value(1, 2));
}

test("a getter throws only after the alias write", () => {
  compare(
    base,
    "const r = ({ get x() { if (src.a === 2) throw new RangeError(); return src.a; } }).x;",
    write,
    "r",
    value(2, 1),
    { error: "RangeError", output: "" }
  );
});

test("a queued reader observes the last write through the alias", () => {
  compare(
    [...base, "Promise.resolve().then(() => { src.seen = src.a; });"],
    "src.a = 3;",
    write,
    "src",
    value(2, { a: 2, seen: 2 }),
    value(2, { a: 3, seen: 3 })
  );
});

test("Acorn-style RegExp reconstruction crosses an independent array", () => {
  const lines = /\r\n?|\n|\u2028|\u2029/;
  const expected = value(1, lines.source);
  compare(
    [`const lines = ${lines};`],
    'const copy = new RegExp(lines.source, "g");',
    "1",
    "copy.source",
    expected,
    expected,
    true,
    standardBuiltins
  );
});

test("source reads the current receiver, including a shadowing property", () => {
  const setup = ["const box = { re: /a/ };"];
  const read = 'const seen = box.re["source"];';
  compare(setup, read, "(box.re = /b/).source", "seen", value("b", "a"), value("b", "b"));
  compare(
    setup,
    read,
    'Object.defineProperty(box.re, "source", {value:"x"}).source',
    "seen",
    value("x", "a"),
    value("x", "x"),
    false,
    standardBuiltins
  );
});

test("instanceof invokes an inherited hook on a noncallable receiver", () => {
  const setup = [
    "const proto = { [Symbol.hasInstance](x) { return this.enabled && x === 7; } };",
    "const rhs = { __proto__: proto, enabled: true };",
  ];
  const check = "const hit = 7 instanceof rhs;";
  compare(setup, check, "1", "hit", value(1, true), value(1, true), true, standardBuiltins);
  compare(setup, check, "rhs.enabled = false", "hit", value(false, true), value(false, false), false, standardBuiltins);
});

test("for-in visits inherited keys in order and observes shadowing", () => {
  const setup = [
    "const proto = { a: 0, b: 1 };",
    "const src = { __proto__: proto, a: 2, c: 3 };",
    'const seen = { keys: "" };',
  ];
  const loop = "(() => { for (var k in src) seen.keys += k; })();";
  const expected = value(1, "acb");
  compare(setup, loop, "1", "seen.keys", expected, expected, true);
  compare(setup, loop, "delete src.a", "seen.keys", value(true, "acb"), value(true, "cab"));
  compare(setup, loop, "delete proto.b", "seen.keys", value(true, "acb"), value(true, "ac"));
});

test("export helper installs lazy getters through a captured defineProperty", () => {
  const setup = [
    "const define = Object.defineProperty;",
    "const install = (out, table) => { for (var k in table) define(out, k, { get: table[k], enumerable: true }); };",
    "const out = {};",
  ];
  const statement = "install(out, { x: () => moved });";
  const expected = value(1, true);
  compare(setup, statement, "1", '"x" in out', expected, expected, true, standardBuiltins);
  compare(setup, statement, '"x" in out', '"x" in out', value(true, true), value(false, true), false, standardBuiltins);
});

test("defineProperty reads inherited descriptor fields before writing", () => {
  const setup = ["const out = {};", "const base = { value: 1 };", "const desc = { __proto__: base };"];
  const statement = 'Object.defineProperty(out, "x", desc);';
  const expected = value(1, 1);
  compare(setup, statement, "1", "out.x", expected, expected, true, standardBuiltins);
  compare(setup, statement, "base.value = 2", "out.x", value(2, 1), value(2, 2), false, standardBuiltins);
});

test("a captureStackTrace feature test observes the host constructor", () => {
  compare(
    [],
    'const supported = "captureStackTrace" in Error;',
    "delete Error.captureStackTrace",
    "supported",
    value(true, true),
    value(true, false),
    false,
    standardBuiltins
  );
});
