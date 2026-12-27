import assert from "node:assert/strict";
import { writeFileSync } from "node:fs";
import path from "node:path";
import { test } from "node:test";
import { observeModule } from "../../../test_support/observe_module.mjs";
import { certifyEquivalence, movedLeaf, movedReadingEntry, stageConsumer, stageMove } from "../../check_move.mjs";

// Keep the ordered descriptor list: object equality ignores key order, and
// JSON alone drops methods and invokes enumerable getters.
function shape(object) {
  return Reflect.ownKeys(object).map((key) => {
    const d = Object.getOwnPropertyDescriptor(object, key);
    const kind = "value" in d ? [typeof d.value, d.writable] : ["accessor", !!d.get, !!d.set];
    return [key, d.enumerable, d.configurable, ...kind];
  });
}

function observe(entry) {
  return observeModule(
    stageConsumer(
      entry,
      `${shape}
       export const own = shape(api.Box);
       export const proto = shape(api.Box.prototype);
       export const input = api.input;
       export const result = api.result;
       export const repeat = new api.Box().value;
       export const effects = api.effects;`
    )
  );
}

function publish(entry, operation, out) {
  const verdict = certifyEquivalence([entry, operation, out]);
  assert.deepEqual(verdict.modules.toSorted(), ["entry.mjs", "moved.mjs"]);
  return path.join(out, "entry.mjs");
}

function program(binding, members) {
  return `const input = 4;
    let effects = "";
    class Box {
      ${members}
      get value() {
        effects += "read;";
        const capture = () => input;
        try { throw 7; } catch (input) {
          ${binding}
          return [capture(), read()];
        }
      }
    }
    const result = new Box().value;
    export { Box, result, effects, input };`;
}

const methods = "static z() {} static a() {} z() {} a() {}";
const capture = "const read = () => input;";
for (const [binding, local] of [
  [capture, 7],
  ["const read = (input = 8) => input;", 8],
  ["function read() { var input = 9; return input; }", 9],
]) {
  for (const members of [methods, "static get z() {} static a() {} get z() {} a() {}"]) {
    test(`move a getter across its captured binding: ${binding} ${members}`, () => {
      const source = program(binding, members);
      const { entry, operation, out } = stageMove(source, [1, 2], movedReadingEntry);
      const expected = observe(entry);
      assert.deepEqual(expected.exports.result, [4, local]);
      assert.equal(expected.exports.effects, "read;read;");
      assert.deepEqual(observe(publish(entry, operation, out)), expected);
    });
  }
}

test("the Node comparison distinguishes key order and accessor descriptors with identical getter results", () => {
  const { entry } = stageMove(program(capture, methods), [1, 2], movedLeaf);
  const original = observe(entry).exports;
  for (const members of [
    "static a() {} static z() {} a() {} z() {}",
    "static get z() {} static a() {} get z() {} a() {}",
  ]) {
    writeFileSync(entry, program(capture, members));
    const changed = observe(entry).exports;
    assert.deepEqual(changed.result, original.result);
    assert.notDeepEqual(changed.own, original.own);
    assert.notDeepEqual(changed.proto, original.proto);
  }
});

for (const first of ["TypeError", "RangeError"]) {
  test(`a moved getter throws ${first} before the second effect`, () => {
    const getter = (error) => `({ get value() { console.log("${error}"); throw new ${error}(); } }).value;`;
    const a = getter(first);
    const b = getter(first === "TypeError" ? "RangeError" : "TypeError");
    const { entry, operation, out } = stageMove(a + b, [0], movedLeaf);
    const original = observeModule(entry);
    assert.deepEqual(original, { output: first + "\n", error: first });
    assert.deepEqual(observeModule(publish(entry, operation, out)), original);

    const swapped = stageMove(a + b, [1], movedLeaf);
    const verdict = certifyEquivalence([swapped.entry, swapped.operation, swapped.out], 1);
    assert.ok(verdict.refusal.scheduleFailure, verdict.reason);
    writeFileSync(swapped.entry, b + a);
    const changed = observeModule(swapped.entry);
    assert.notEqual(changed.output, original.output);
    assert.notEqual(changed.error, original.error);
  });
}
