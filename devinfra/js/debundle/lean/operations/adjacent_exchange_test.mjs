import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../TestSupport/observe_module.mjs";

function split(source, units) {
  const tmp = mkdtempSync(path.join(process.env.TEST_TMPDIR, "adjacent-"));
  const entry = path.join(tmp, "entry.mjs");
  const ops = path.join(tmp, "operations.json");
  const out = path.join(tmp, "split");
  writeFileSync(entry, source);
  writeFileSync(ops, JSON.stringify([{ source: "entry.mjs", target: "worker.mjs", units }]));
  const run = spawnSync(process.env.OPERATIONS, ["--placement-only", entry, ops, out], { encoding: "utf8" });
  assert.ifError(run.error);
  return { entry, out, run };
}

test("exchange a local declaration with a subclass of an initialized local base", () => {
  const source = [
    'class Base { name() { return "base"; } }',
    'const separator = " ";',
    'class Derived extends Base { name() { return super.name() + "!"; } }',
    "class Further extends Derived {}",
    "console.log(new Further().name() + separator + (new Further() instanceof Base));",
  ].join("\n");
  const { entry, out, run } = split(source, [0, 2, 3]);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  assert.deepEqual(observeModule(entry), { output: "base! true\n", exports: {} });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
});

for (const [name, declaration, observed, value] of [
  ["ambient superclass", "class Missing extends Error {}", 'new Missing("missing").message', "missing"],
  [
    "computed iterator method",
    'class Items { [Symbol.iterator]() { return ["item"][Symbol.iterator](); } }',
    '[...new Items()].join(",")',
    "item",
  ],
]) {
  test(`exchange a local declaration with a class using ${name}`, () => {
    const { entry, out, run } = split(`const marker = ":"; ${declaration} console.log(marker + ${observed});`, [1]);
    assert.equal(run.status, 0, run.stdout + run.stderr);
    const before = observeModule(entry);
    assert.deepEqual(before, { output: `:${value}\n`, exports: {} });
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), before);
  });
}

test("moving a subclass ahead of the earlier base would read its TDZ", () => {
  const source = "class Base {} class Derived extends Base {} export { Derived };";
  const { out, run } = split(source, [1]);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.equal(JSON.parse(run.stdout).status, "rejected");
  assert.equal(existsSync(out), false);
});

test("exchange an independent literal with an enum IIFE whose first write calls a setter", () => {
  const source = [
    'const retained = "done";',
    'var Kind = (e => (e.enumMember = "set", e))(Kind || {});',
    'console.log(retained, Object.hasOwn(Kind, "enumMember"));',
  ].join("\n");
  const { entry, out, run } = split(source, [1]);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const host = path.join(path.dirname(entry), "setter.mjs");
  writeFileSync(host, 'Object.defineProperty(Object.prototype, "enumMember", { set(v) { console.log(v); } });');
  const before = observeModule(entry, host);
  assert.deepEqual(before, { output: "set\ndone false\n", exports: {} });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), before);
});

test("an enum IIFE cannot cross another observable action", () => {
  const source = 'console.log("before"); var Kind = (e => (e.enumMember = "set", e))(Kind || {});';
  const { out, run } = split(source, [1]);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.equal(JSON.parse(run.stdout).status, "rejected");
  assert.equal(existsSync(out), false);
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
    const { entry, out, run } = split(source, [2]);
    assert.equal(run.status, 0, run.stdout + run.stderr);
    const host = path.join(path.dirname(entry), "setter.mjs");
    writeFileSync(host, `Object.defineProperty(Object.prototype, "${field}", { set(v) { console.log(v); } });`);
    const before = observeModule(entry, host);
    assert.deepEqual(before, { output: "label\na b false\n", exports: {} });
    assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), before);
  });
}

test("an enum cannot cross a local declaration that its initializer reads", () => {
  const source = 'const first = "a"; const second = "b"; var Kind = (e => (e.member = second, e))(Kind || {});';
  const { out, run } = split(source, [2]);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.equal(JSON.parse(run.stdout).status, "rejected");
  assert.equal(existsSync(out), false);
});

test("advance a string assignment on a fresh null-prototype receiver across a log", () => {
  const source = 'console.log("before"); const label = ({ __proto__: null }.enumMember = "label"); export { label };';
  const { entry, out, run } = split(source, [1]);
  assert.equal(run.status, 0, run.stdout + run.stderr);
  const host = path.join(path.dirname(entry), "setter.mjs");
  writeFileSync(
    host,
    'Object.defineProperty(Object.prototype, "enumMember", { set() { console.log("inherited"); } });'
  );
  const before = observeModule(entry, host);
  assert.deepEqual(before, { output: "before\n", exports: { label: "label" } });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), before);
});

test("refuse the same assignment when the receiver inherits from Object.prototype", () => {
  const source = 'console.log("before"); const label = ({}.enumMember = "label"); export { label };';
  const { out, run } = split(source, [1]);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.equal(JSON.parse(run.stdout).status, "rejected");
  assert.equal(existsSync(out), false);
});

for (const fallback of ["{ __proto__: null }", "Kind || { __proto__: null }"]) {
  test(`advance a string enum returning its fresh ${fallback} receiver across a log`, () => {
    const source = [
      'console.log("before");',
      `var Kind = (e => (e.enumMember = "label", e))(${fallback});`,
      'console.log(Object.hasOwn(Kind, "enumMember"), Object.getPrototypeOf(Kind) === null);',
      "export { Kind };",
    ].join("\n");
    const { entry, out, run } = split(source, [1]);
    assert.equal(run.status, 0, run.stdout + run.stderr);
    const host = path.join(path.dirname(entry), "setter.mjs");
    writeFileSync(host, 'Object.defineProperty(Object.prototype, "enumMember", { set() { throw Error(); } });');
    const before = observeModule(entry, host);
    assert.deepEqual(before, { output: "before\ntrue true\n", exports: { Kind: { enumMember: "label" } } });
    assert.deepEqual(observeModule(path.join(out, "entry.mjs"), host), before);
  });
}

test("a prior write to the enum cell can select an existing receiver", () => {
  const source = [
    "Kind = { set enumMember(v) { console.log(v); } };",
    'console.log("before");',
    'var Kind = (e => (e.enumMember = "label", e))(Kind || { __proto__: null });',
  ].join("\n");
  const { entry, out, run } = split(source, [0, 2]);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.equal(JSON.parse(run.stdout).status, "rejected");
  assert.equal(existsSync(out), false);
  assert.deepEqual(observeModule(entry), { output: "before\nlabel\n", exports: {} });
});

test("reject an enum arrow writing a different receiver even with a null-prototype argument", () => {
  const source = [
    'console.log("before");',
    'var Kind = (e => (({}).enumMember = "label", e))({ __proto__: null });',
  ].join("\n");
  const { out, run } = split(source, [1]);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  const verdict = JSON.parse(run.stdout);
  assert.equal(verdict.status, "rejected");
  assert.deepEqual(
    verdict.refusal.scheduleFailure.movedUnits.map(({ id }) => id),
    [1]
  );
  assert.equal(existsSync(out), false);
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
    const { entry, out, run } = split(source, [0, 2]);
    assert.equal(run.status, 0, run.stdout + run.stderr);
    assert.equal(JSON.parse(run.stdout).guarantee, "all-outcomes");
    const before = observeModule(entry);
    assert.deepEqual(before, { output: "", exports: { result: [true, "./font.woff2"] } });
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), before);
  });
}

test("an alias cannot cross the literal that initializes its source", () => {
  const source = `var alias = asset; ${literal} export const result = typeof alias;`;
  const { entry, out, run } = split(source, [1]);
  assert.equal(run.status, 1, run.stdout + run.stderr);
  assert.equal(JSON.parse(run.stdout).status, "rejected");
  assert.deepEqual(observeModule(entry), { output: "", exports: { result: "undefined" } });
  assert.equal(existsSync(out), false);
});
