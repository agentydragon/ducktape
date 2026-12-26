import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../test_support/observe_module.mjs";
import {
  movedLeaf,
  movedReadingEntry,
  certifyMove,
  previewMove,
  refuseAdvance,
  refuseSchedule,
  refuseStagedSchedule,
  stageMove,
} from "../../check_move.mjs";

function preview(source, units, stop = "console") {
  return previewMove(source, units, movedLeaf, { stop });
}

test("exchange a local declaration with a subclass of an initialized local base", () => {
  const source = [
    'class Base { name() { return "base"; } }',
    'const separator = " ";',
    'class Derived extends Base { name() { return super.name() + "!"; } }',
    "class Further extends Derived {}",
    "console.log(new Further().name() + separator + (new Further() instanceof Base));",
  ].join("\n");
  const { entry, emitted } = preview(source, [0, 2, 3]);
  assert.deepEqual(observeModule(entry), { output: "base! true\n", exports: {} });
  assert.deepEqual(observeModule(emitted), observeModule(entry));
});

test("moving a subclass ahead of the earlier base would read its TDZ", () => {
  const source = "class Base {} class Derived extends Base {} export { Derived };";
  refuseSchedule(source, [1], movedReadingEntry);
});

test("an enum IIFE cannot cross another observable action", () => {
  const source = 'console.log("before"); var Kind = (e => (e.enumMember = "set", e))(Kind || {});';
  refuseAdvance(source, [1], movedLeaf);
});

test("an enum cannot cross a local declaration that its initializer reads", () => {
  const source = 'const first = "a"; const second = "b"; var Kind = (e => (e.member = second, e))(Kind || {});';
  refuseSchedule(source, [2], movedReadingEntry);
});

test("refuse the same assignment when the receiver inherits from Object.prototype", () => {
  const source = 'console.log("before"); const label = ({}.enumMember = "label"); export { label };';
  refuseAdvance(source, [1], movedLeaf);
});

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
  const { entry, operation, out } = stageMove(source, [1], movedLeaf);
  refuseStagedSchedule([entry, operation, out]);
  assert.deepEqual(observeModule(entry), { output: "", exports: { result: "undefined" } });
  const early = path.join(path.dirname(entry), "early.mjs");
  writeFileSync(early, `${literal} var alias = asset; export const result = typeof alias;`);
  assert.deepEqual(observeModule(early), { output: "", exports: { result: "string" } });
});
