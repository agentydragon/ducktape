import assert from "node:assert/strict";
import { copyFileSync, existsSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../testing/observe_module.mjs";
import { debundle } from "../../check_move.mjs";
import { stageExistingSelectorSpec, stageSelectorSpec } from "./spec_helpers.mjs";

const fixture = path.join(import.meta.dirname, "../../fixtures", "classes");

function splitAndObserve(modules) {
  const staged = stageExistingSelectorSpec(path.join(fixture, "entry.mjs"), modules, { flags: ["--placement-only"] });
  const verdict = debundle(staged.args);
  copyFileSync(path.join(fixture, "consumer.mjs"), path.join(staged.out, "consumer.mjs"));
  return { modules: verdict.modules.toSorted(), observed: observeModule(path.join(staged.out, "consumer.mjs")) };
}

const original = observeModule(path.join(fixture, "consumer.mjs"));

test("the class fixture observes identity, statics, getters and inheritance", () => {
  assert.deepEqual(original, {
    output:
      "point:1 true\n" +
      "true true bad token 3\n" +
      "true true 5 Span range\n" +
      "true true point:1 true\n" +
      "1 true false\n" +
      "true true Failure lost\n",
    exports: {},
  });
});

test("a moved class keeps its identity for the prototype patch that stays behind", () => {
  const { modules, observed } = splitAndObserve([{ id: "errors", members: ["ParseError"] }]);
  assert.deepEqual(modules, ["entry.mjs", "main/errors.mjs"]);
  assert.deepEqual(observed, original);
});

test("peel classes front to back, moving subclasses after their parents", () => {
  const { modules, observed } = splitAndObserve([
    { id: "errors", members: ["ParseError"] },
    {
      id: "patch",
      imports: ["errors"],
      sourceMatches: [{ match: "ParseError.prototype.__proto__ = Error.prototype;", claimStatement: true }],
    },
    { id: "span", members: ["Span"] },
    { id: "point", members: ["Point"], imports: ["span"] },
    { id: "failure", members: ["Failure"] },
  ]);
  assert.deepEqual(modules, [
    "entry.mjs",
    "main/errors.mjs",
    "main/failure.mjs",
    "main/patch.mjs",
    "main/point.mjs",
    "main/span.mjs",
  ]);
  assert.deepEqual(observed, original);
});

function rejectMove(input, member, imports, reason) {
  const staged = stageSelectorSpec(input, [{ id: "worker", members: [member], imports }], {
    flags: ["--placement-only"],
  });
  assert.match(debundle(staged.args, 1).reason, reason);
  assert.equal(existsSync(staged.out), false);
}

test("refuse moving a subclass ahead of the parent that stays behind", () => {
  rejectMove(
    "class Base { method() { return 1; } } class Derived extends Base {} console.log(new Derived().method());",
    "Derived",
    ["main"],
    /entry exports resolve to different linked cells/
  );
});

test("refuse a class with a static member named prototype", () => {
  // An early SyntaxError: the parser refuses it before CoreJS sees the class.
  rejectMove(
    "class Box { static prototype() { return 1; } } export { Box };",
    "Box",
    [],
    /static (?:property named|class method called) prototype/
  );
});
