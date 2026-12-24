import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../TestSupport/observe_module.mjs";
import { movedLeaf, movedReadingEntry, certifyMove, previewMove, refuseAdvance, stageMove } from "../../check_move.mjs";

function preview(source, units, stop = "console", level = "up-to-stop") {
  return previewMove(source, units, movedLeaf, { stop, level });
}

test("exchange a local declaration with a subclass of an initialized local base", () => {
  const source = [
    'class Base { name() { return "base"; } }',
    'const separator = " ";',
    'class Derived extends Base { name() { return super.name() + "!"; } }',
    "class Further extends Derived {}",
    "console.log(new Further().name() + separator + (new Further() instanceof Base));",
  ].join("\n");
  const { entry, emitted } = preview(source, [0, 2, 3], "console", "all-outcomes");
  assert.deepEqual(observeModule(entry), { output: "base! true\n", exports: {} });
  assert.deepEqual(observeModule(emitted), observeModule(entry));
});

for (const [name, declaration, observed, value, binding] of [
  ["ambient superclass", "class Missing extends Error {}", 'new Missing("missing").message', "missing", "Error"],
  [
    "computed iterator method",
    'class Items { [Symbol.iterator]() { return ["item"][Symbol.iterator](); } }',
    '[...new Items()].join(",")',
    "item",
    "Symbol",
  ],
]) {
  test(`exchange a local declaration with a class using ${name}`, () => {
    const { entry, emitted } = preview(
      `const marker = ":"; ${declaration} console.log(marker + ${observed});`,
      [1],
      binding
    );
    const before = observeModule(entry);
    assert.deepEqual(before, { output: `:${value}\n`, exports: {} });
    assert.deepEqual(observeModule(emitted), before);
  });
}

test("moving a subclass ahead of the earlier base would read its TDZ", () => {
  const source = "class Base {} class Derived extends Base {} export { Derived };";
  refuseAdvance(source, [1], movedReadingEntry);
});

test("exchange an independent literal with an enum IIFE whose first write calls a setter", () => {
  const source = [
    'const retained = "done";',
    'var Kind = (e => (e.enumMember = "set", e))(Kind || {});',
    'console.log(retained, Object.hasOwn(Kind, "enumMember"));',
  ].join("\n");
  const { entry, emitted } = preview(source, [1]);
  const host = path.join(path.dirname(entry), "setter.mjs");
  writeFileSync(host, 'Object.defineProperty(Object.prototype, "enumMember", { set(v) { console.log(v); } });');
  const before = observeModule(entry, host);
  assert.deepEqual(before, { output: "set\ndone false\n", exports: {} });
  assert.deepEqual(observeModule(emitted, host), before);
});

test("an enum IIFE cannot cross another observable action", () => {
  const source = 'console.log("before"); var Kind = (e => (e.enumMember = "set", e))(Kind || {});';
  refuseAdvance(source, [1], movedLeaf);
});

for (const [name, initializer, field] of [
  ["string", 'e.enumMember = "label"', "enumMember"],
  ["numeric reverse", 'e[e.enumMember = 731] = "label"', "731"],
]) {
  test(`advance a ${name} enum across two independent declarations with a live setter`, () => {
    const source = [
      'const first = "a";',
      'const second = "b";',
      `var Kind = (e => (${initializer}, e))(Kind || {});`,
      `console.log(first, second, Object.hasOwn(Kind, "${field}"));`,
    ].join("\n");
    const { entry, emitted } = preview(source, [2]);
    const host = path.join(path.dirname(entry), "setter.mjs");
    writeFileSync(host, `Object.defineProperty(Object.prototype, "${field}", { set(v) { console.log(v); } });`);
    const before = observeModule(entry, host);
    assert.deepEqual(before, { output: "label\na b false\n", exports: {} });
    assert.deepEqual(observeModule(emitted, host), before);
  });
}

test("an enum cannot cross a local declaration that its initializer reads", () => {
  const source = 'const first = "a"; const second = "b"; var Kind = (e => (e.member = second, e))(Kind || {});';
  refuseAdvance(source, [2], movedReadingEntry);
});

test("advance a string assignment on a fresh null-prototype receiver across a log", () => {
  const source = 'console.log("before"); const label = ({ __proto__: null }.enumMember = "label"); export { label };';
  const { entry, emitted } = preview(source, [1]);
  const host = path.join(path.dirname(entry), "setter.mjs");
  writeFileSync(
    host,
    'Object.defineProperty(Object.prototype, "enumMember", { set() { console.log("inherited"); } });'
  );
  const before = observeModule(entry, host);
  assert.deepEqual(before, { output: "before\n", exports: { label: "label" } });
  assert.deepEqual(observeModule(emitted, host), before);
});

test("refuse the same assignment when the receiver inherits from Object.prototype", () => {
  const source = 'console.log("before"); const label = ({}.enumMember = "label"); export { label };';
  refuseAdvance(source, [1], movedLeaf);
});

for (const fallback of ["{ __proto__: null }", "Kind || { __proto__: null }"]) {
  test(`advance a string enum returning its fresh ${fallback} receiver across a log`, () => {
    const source = [
      'console.log("before");',
      `var Kind = (e => (e.enumMember = "label", e))(${fallback});`,
      'console.log(Object.hasOwn(Kind, "enumMember"), Object.getPrototypeOf(Kind) === null);',
      "export { Kind };",
    ].join("\n");
    const { entry, emitted } = preview(source, [1]);
    const host = path.join(path.dirname(entry), "setter.mjs");
    writeFileSync(host, 'Object.defineProperty(Object.prototype, "enumMember", { set() { throw Error(); } });');
    const before = observeModule(entry, host);
    assert.deepEqual(before, { output: "before\ntrue true\n", exports: { Kind: { enumMember: "label" } } });
    assert.deepEqual(observeModule(emitted, host), before);
  });
}

test("a prior write to the enum cell can select an existing receiver", () => {
  const source = [
    "Kind = { set enumMember(v) { console.log(v); } };",
    'console.log("before");',
    'var Kind = (e => (e.enumMember = "label", e))(Kind || { __proto__: null });',
  ].join("\n");
  const entry = refuseAdvance(source, [0, 2], movedLeaf);
  assert.deepEqual(observeModule(entry), { output: "before\nlabel\n", exports: {} });
});

test("reject an enum arrow writing a different receiver even with a null-prototype argument", () => {
  const source = [
    'console.log("before");',
    'var Kind = (e => (({}).enumMember = "label", e))({ __proto__: null });',
  ].join("\n");
  refuseAdvance(source, [1], movedLeaf);
});

const alias = "var alias = implementation;";
const literal = 'var asset = "./font.woff2";';

for (const [label, first, second] of [
  ["a string ahead of an initialized alias", alias, literal],
  ["an initialized alias ahead of a string", literal, alias],
]) {
  test(`exchange ${label}`, () => {
    const source = `var implementation = class Implementation {}; ${first} ${second}
      export const result = [alias === implementation, asset];`;
    const { entry, operation, out } = stageMove(source, [0, 2], movedLeaf);
    certifyMove(entry, operation, out);
    const before = observeModule(entry);
    assert.deepEqual(before, { output: "", exports: { result: [true, "./font.woff2"] } });
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), before);
  });
}

test("an alias cannot cross the literal that initializes its source", () => {
  const source = `var alias = asset; ${literal} export const result = typeof alias;`;
  const entry = refuseAdvance(source, [1], movedLeaf);
  assert.deepEqual(observeModule(entry), { output: "", exports: { result: "undefined" } });
  const early = path.join(path.dirname(entry), "early.mjs");
  writeFileSync(early, `${literal} var alias = asset; export const result = typeof alias;`);
  assert.deepEqual(observeModule(early), { output: "", exports: { result: "string" } });
});
