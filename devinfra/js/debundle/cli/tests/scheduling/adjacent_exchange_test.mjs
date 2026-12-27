import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { runSelectorSpec } from "./yaml_spec_helpers.mjs";

function split(source, bindings, { imports = [], expectedExit = 0, mode = "certified_startup" } = {}) {
  return runSelectorSpec({
    source,
    owners: [{ name: "moved", bindings, imports }],
    host: mode === "placement_only" ? { builtins: ["ecmascript"] } : undefined,
    mode,
    expectedExit,
  });
}

test("exchange a local declaration with a subclass of an initialized local base", () => {
  const source = [
    'class Base { name() { return "base"; } }',
    'const separator = " ";',
    'class Derived extends Base { name() { return super.name() + "!"; } }',
    "class Further extends Derived {}",
    "console.log(new Further().name() + separator + (new Further() instanceof Base));",
  ].join("\n");
  const { entry, out } = split(source, ["Base", "Derived", "Further"], { mode: "placement_only" });
  assert.deepEqual(observeModule(entry), { output: "base! true\n", exports: {} });
  assert.deepEqual(observeModule(path.join(out, "entry.mjs")), observeModule(entry));
});

test("moving a subclass ahead of the earlier base would read its TDZ", () => {
  const source = "class Base {} class Derived extends Base {} export { Derived };";
  const { verdict } = split(source, ["Derived"], { imports: [{ chunk: "main" }], expectedExit: 1 });
  assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
});

test("an enum IIFE cannot cross another observable action", () => {
  const source = 'console.log("before"); var Kind = (e => (e.enumMember = "set", e))(Kind || {});';
  assert.ok(split(source, ["Kind"], { expectedExit: 1 }).verdict.refusal.scheduleFailure);
});

test("an enum cannot cross a local declaration that its initializer reads", () => {
  const source = 'const first = "a"; const second = "b"; var Kind = (e => (e.member = second, e))(Kind || {});';
  assert.ok(split(source, ["Kind"], { imports: [{ chunk: "main" }], expectedExit: 1 }).verdict.refusal.scheduleFailure);
});

test("refuse the same assignment when the receiver inherits from Object.prototype", () => {
  const source = 'console.log("before"); const label = ({}.enumMember = "label"); export { label };';
  assert.ok(split(source, ["label"], { expectedExit: 1 }).verdict.refusal.scheduleFailure);
});

test("a prior write to the enum cell can select an existing receiver", () => {
  const assignment = "Kind = { set enumMember(v) { console.log(v); } };";
  const source = [
    assignment,
    'console.log("before");',
    'var Kind = (e => (e.enumMember = "label", e))(Kind || { __proto__: null });',
  ].join("\n");
  const { entry, verdict } = split(source, ["Kind"], {
    sourceMatches: [{ match: assignment, claimStatement: true }],
    expectedExit: 1,
  });
  assert.equal(verdict.status, "rejected");
  assert.deepEqual(observeModule(entry), { output: "before\nlabel\n", exports: {} });
});

test("reject an enum arrow writing a different receiver even with a null-prototype argument", () => {
  const source = [
    'console.log("before");',
    'var Kind = (e => (({}).enumMember = "label", e))({ __proto__: null });',
  ].join("\n");
  assert.ok(split(source, ["Kind"], { expectedExit: 1 }).verdict.refusal.scheduleFailure);
});

const alias = "var alias = implementation;";
const literal = 'var asset = "./font.woff2";';
for (const [label, first, second] of [
  ["a string ahead of an initialized alias", alias, literal],
  ["an initialized alias ahead of a string", literal, alias],
]) {
  test(`exchange ${label}`, () => {
    const source = `var implementation = class Implementation {}; ${first} ${second}\nexport const result = [alias === implementation, asset];`;
    const { entry, out, verdict } = split(source, ["implementation", "asset"]);
    assert.equal(verdict.guarantee, "all_outcomes");
    const before = observeModule(entry);
    assert.deepEqual(before, { output: "", exports: { result: [true, "./font.woff2"] } });
    assert.deepEqual(observeModule(path.join(out, "entry.mjs")), before);
  });
}

test("an alias cannot cross the literal that initializes its source", () => {
  const source = `var alias = asset; ${literal} export const result = typeof alias;`;
  const { entry, verdict } = split(source, ["asset"], { expectedExit: 1 });
  assert.equal(verdict.status, "rejected");
  assert.deepEqual(observeModule(entry), { output: "", exports: { result: "undefined" } });
  const early = path.join(path.dirname(entry), "early.mjs");
  writeFileSync(early, `${literal} var alias = asset; export const result = typeof alias;`);
  assert.deepEqual(observeModule(early), { output: "", exports: { result: "string" } });
});
